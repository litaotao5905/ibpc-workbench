import http from "node:http";
import { isIPv4 } from "node:net";
import fs from "node:fs";
import path from "node:path";
import crypto from "node:crypto";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";

process.env.PI_OFFLINE = "1";

function findPiPackageEntry() {
  const candidates = [];
  if (process.env.PI_PACKAGE_ROOT) {
    candidates.push(process.env.PI_PACKAGE_ROOT);
  }
  const home = process.env.HOME || "";
  candidates.push(
    "/usr/local/lib/node_modules/@earendil-works/pi-coding-agent",
    "/usr/lib/node_modules/@earendil-works/pi-coding-agent",
    path.join(home, ".local/lib/node_modules/@earendil-works/pi-coding-agent"),
    "/opt/homebrew/lib/node_modules/@earendil-works/pi-coding-agent",
  );
  for (const dir of candidates) {
    const entry = path.join(dir, "dist", "index.js");
    if (fs.existsSync(entry)) {
      return entry;
    }
  }
  throw new Error("Unable to locate @earendil-works/pi-coding-agent dist/index.js");
}

function findPiAiEntry(piPkgRoot) {
  const candidates = [
    path.join(piPkgRoot, "node_modules/@earendil-works/pi-ai/dist/index.js"),
    path.join(path.dirname(piPkgRoot), "pi-ai/dist/index.js"),
  ];
  for (const p of candidates) {
    if (fs.existsSync(p)) return p;
  }
  const req = createRequire(path.join(piPkgRoot, "package.json"));
  const compatPath = req.resolve("@earendil-works/pi-ai/compat");
  const idx = path.join(path.dirname(compatPath), "index.js");
  if (fs.existsSync(idx)) return idx;
  throw new Error("Unable to locate @earendil-works/pi-ai dist/index.js");
}

const piEntry = findPiPackageEntry();
const piPkgRoot = path.dirname(path.dirname(piEntry));
const piCodingAgent = await import(pathToFileURL(piEntry).href);
const piAi = await import(pathToFileURL(findPiAiEntry(piPkgRoot)).href);

const {
  createAgentSession,
  ModelRuntime,
  SessionManager,
  SettingsManager,
  defineTool,
  createExtensionRuntime,
} = piCodingAgent;
const { InMemoryCredentialStore } = piAi;

const proxyEnabled = ["http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY"]
  .some((key) => Boolean(process.env[key]));
const noProxy = (process.env.no_proxy ?? process.env.NO_PROXY ?? "").toLowerCase().split(/[\s,]+/);
const dispatcherOptions = {
  bodyTimeout: 300_000,
  headersTimeout: 300_000,
  connect: { autoSelectFamilyAttemptTimeout: 2_000 },
};
let proxyDispatcher;
if (proxyEnabled) {
  // Pi's CLI normally installs its npm Undici fetch and dispatcher. Do this
  // before wrapping fetch, while Pi can still replace the original.
  const dispatcherPath = path.join(piPkgRoot, "dist", "core", "http-dispatcher.js");
  const hasPiDispatcher = fs.existsSync(dispatcherPath);
  if (hasPiDispatcher) {
    const { configureHttpDispatcher } = await import(pathToFileURL(dispatcherPath).href);
    configureHttpDispatcher();
  }

  const require = createRequire(path.resolve(piPkgRoot, "package.json"));
  const undici = require("undici");
  if (!hasPiDispatcher) {
    undici.setGlobalDispatcher(new undici.EnvHttpProxyAgent(dispatcherOptions));
    undici.install?.();
  }
  const envDispatcher = undici.getGlobalDispatcher();
  let directAgent;
  proxyDispatcher = {
    dispatch(options, handler) {
      // Check each origin separately, including redirects followed by fetch.
      const dispatcher = matchesNoProxy(new URL(options.origin), noProxy)
        ? (directAgent ??= new undici.Agent(dispatcherOptions))
        : envDispatcher;
      return dispatcher.dispatch(options, handler);
    },
  };
}

function ipv4Number(ip) {
  return ip.split(".").reduce((value, octet) => value * 256 + Number(octet), 0);
}

function matchesNoProxy(url, entries) {
  const host = url.hostname.toLowerCase();
  const port = url.port || (url.protocol === "https:" ? "443" : "80");
  if (host === "localhost" || host === "[::1]" || (isIPv4(host) && host.startsWith("127."))) {
    return true;
  }
  return entries.some((entry) => {
    if (entry === "*") return true;
    if (entry.includes("/")) {
      const [network, prefix, extra] = entry.split("/");
      if (extra !== undefined || !isIPv4(host) || !isIPv4(network) ||
          !/^\d{1,2}$/.test(prefix) || Number(prefix) > 32) return false;
      const size = 2 ** (32 - Number(prefix));
      return Math.floor(ipv4Number(host) / size) === Math.floor(ipv4Number(network) / size);
    }
    const [, pattern, entryPort] = /^(\[[^\]]+\]|[^:]+)(?::(\d+))?$/.exec(entry) || [];
    if (!pattern || (entryPort && entryPort !== port)) return false;
    if (pattern.startsWith("*.")) return host.endsWith(pattern.slice(1));
    if (pattern.startsWith(".")) return host.endsWith(pattern);
    return host === pattern || (!isIPv4(pattern) && host.endsWith("." + pattern));
  });
}

// Tool calls go directly to the Go loopback listener, even when the container
// sets an environment proxy without a localhost exception.
function postToolCallback(url, token, payload, signal) {
  return new Promise((resolve, reject) => {
    const request = http.request(url, {
      agent: false,
      method: "POST",
      headers: { "content-type": "application/json", "x-callback-token": token },
      signal,
    }, async (response) => {
      try {
        response.setEncoding("utf8");
        let text = "";
        for await (const chunk of response) text += chunk;
        resolve({ status: response.statusCode, text });
      } catch (error) {
        reject(error);
      }
    });
    request.on("error", reject);
    request.end(JSON.stringify(payload));
  });
}

// Support upstream OpenAI-compatible proxies that return non-streaming application/json
// even when pi-ai sends stream: true. Passes streaming responses through untouched.
const origFetch = globalThis.fetch.bind(globalThis);
globalThis.fetch = async (input, init) => {
  const res = await origFetch(input, proxyDispatcher && !init?.dispatcher
    ? { ...init, dispatcher: proxyDispatcher }
    : init);
  const url = typeof input === "string" ? input : (input && input.url) || "";
  if (!url.includes("/chat/completions")) {
    return res;
  }
  const ctype = (res.headers.get("content-type") || "").toLowerCase();
  if (ctype.includes("text/event-stream") || !res.ok) {
    return res;
  }
  const rawText = await res.text();
  if (rawText.trimStart().startsWith("data:")) {
    return new Response(rawText, {
      status: res.status,
      headers: { "content-type": "text/event-stream; charset=utf-8" },
    });
  }
  try {
    const parsed = JSON.parse(rawText);
    const choice = parsed?.choices?.[0];
    if (!choice || !choice.message) {
      return new Response(rawText, { status: res.status, headers: res.headers });
    }
    const id = parsed.id || `chatcmpl-${Date.now()}`;
    const model = parsed.model || "custom";
    const created = parsed.created || Math.floor(Date.now() / 1000);
    const lines = [];
    const msg = choice.message;
    const roleDelta = { role: "assistant" };
    if (typeof msg.content === "string" && msg.content.length > 0) {
      roleDelta.content = msg.content;
    }
    for (const field of ["reasoning_content", "reasoning", "reasoning_text"]) {
      if (typeof msg[field] === "string" && msg[field].length > 0) {
        roleDelta[field] = msg[field];
        break;
      }
    }
    if (Array.isArray(msg.tool_calls) && msg.tool_calls.length > 0) {
      roleDelta.tool_calls = msg.tool_calls.map((tc, idx) => ({
        index: typeof tc.index === "number" ? tc.index : idx,
        id: tc.id || `call_${idx}`,
        type: tc.type || "function",
        function: {
          name: tc.function?.name || "",
          arguments: typeof tc.function?.arguments === "string"
            ? tc.function.arguments
            : JSON.stringify(tc.function?.arguments || {}),
        },
      }));
    }
    lines.push(`data: ${JSON.stringify({ id, object: "chat.completion.chunk", created, model, choices: [{ index: 0, delta: roleDelta, finish_reason: null }] })}\n\n`);
    lines.push(`data: ${JSON.stringify({ id, object: "chat.completion.chunk", created, model, choices: [{ index: 0, delta: {}, finish_reason: choice.finish_reason || (Array.isArray(msg.tool_calls) && msg.tool_calls.length > 0 ? "tool_calls" : "stop") }] })}\n\n`);
    lines.push("data: [DONE]\n\n");
    return new Response(lines.join(""), {
      status: res.status,
      headers: { "content-type": "text/event-stream; charset=utf-8" },
    });
  } catch {
    return new Response(rawText, { status: res.status, headers: res.headers });
  }
};

const SIDECAR_TOKEN = process.env.PI_SIDECAR_TOKEN || "";
if (!SIDECAR_TOKEN) {
  console.error("PI_SIDECAR_TOKEN is required");
  process.exit(2);
}

function validToken(headerVal) {
  const actual = Buffer.from(String(headerVal || ""), "utf8");
  const expected = Buffer.from(SIDECAR_TOKEN, "utf8");
  if (actual.length !== expected.length) return false;
  return crypto.timingSafeEqual(actual, expected);
}

async function readJsonBody(req, maxBytes = 48 * 1024 * 1024) {
  const chunks = [];
  let total = 0;
  for await (const chunk of req) {
    total += chunk.length;
    if (total > maxBytes) {
      throw new Error("request payload too large");
    }
    chunks.push(chunk);
  }
  const text = Buffer.concat(chunks).toString("utf8");
  return text ? JSON.parse(text) : {};
}

function normalizeBaseUrl(rawUrl) {
  let u = String(rawUrl || "").trim().replace(/\/+$/, "");
  if (u.endsWith("/chat/completions")) {
    u = u.slice(0, -"/chat/completions".length);
  }
  return u;
}

function buildDynamicModel(mc) {
  const baseUrl = normalizeBaseUrl(mc.base_url);
  const modelId = String(mc.model || "").trim();
  const isDeepSeek = /deepseek/i.test(baseUrl) || /deepseek/i.test(modelId);
  const samplingParams = {};
  if (typeof mc.temperature === "number" && Number.isFinite(mc.temperature)) {
    samplingParams.temperature = mc.temperature;
  }
  const maxTokens = typeof mc.max_tokens === "number" && mc.max_tokens > 0 ? mc.max_tokens : 4096;
  samplingParams.max_tokens = maxTokens;
  if (mc.no_thinking && isDeepSeek) {
    samplingParams.thinking = { type: "disabled" };
  }
  return {
    id: modelId,
    name: modelId,
    api: "openai-completions",
    provider: "custom-openai",
    baseUrl,
    reasoning: isDeepSeek && !mc.no_thinking,
    input: ["text", "image"],
    cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
    contextWindow: Math.max(isDeepSeek ? 262144 : 128000, maxTokens * 2),
    maxTokens,
    samplingParams,
    compat: {
      supportsDeveloperRole: false,
      supportsReasoningEffort: false,
      supportsStore: false,
      supportsUsageInStreaming: false,
      supportsStrictMode: false,
      maxTokensField: "max_tokens",
      thinkingFormat: isDeepSeek ? "deepseek" : "openai",
    },
  };
}

function createInlineResourceLoader(systemPrompt, extensionFactories) {
  const runtime = createExtensionRuntime();
  const extensions = [];
  const noopApi = (factory) => {
    const handlers = new Map();
    const api = {
      on(event, fn) {
        if (!handlers.has(event)) handlers.set(event, []);
        handlers.get(event).push(fn);
      },
      registerTool() {},
      registerCommand() {},
      registerShortcut() {},
      registerFlag() {},
      registerMessageRenderer() {},
      sendMessage() {},
      sendUserMessage() {},
      appendEntry() {},
      setSessionName() {},
      getSessionName() {},
      setLabel() {},
      exec: async () => ({ stdout: "", stderr: "", code: 1, killed: false }),
      getActiveTools: () => [],
      getAllTools: () => [],
      setActiveTools() {},
      getCommands: () => [],
      getThinkingLevel: () => "off",
      setThinkingLevel() {},
      events: { on() {}, off() {}, emit() {} },
    };
    factory(api);
    return {
      path: "<inline>",
      resolvedPath: "<inline>",
      hidden: false,
      sourceInfo: { source: "inline", scope: "session" },
      handlers,
      tools: new Map(),
      messageRenderers: new Map(),
      commands: new Map(),
      flags: new Map(),
      shortcuts: new Map(),
    };
  };
  for (const factory of extensionFactories || []) {
    extensions.push(noopApi(factory));
  }
  return {
    getExtensions: () => ({ extensions, errors: [], runtime }),
    getSkills: () => ({ skills: [], diagnostics: [] }),
    getPrompts: () => ({ prompts: [], diagnostics: [] }),
    getThemes: () => ({ themes: [], diagnostics: [] }),
    getAgentsFiles: () => ({ agentsFiles: [] }),
    getSystemPrompt: () => systemPrompt,
    getSystemPromptSource: () => undefined,
    getAppendSystemPrompt: () => [],
    getAppendSystemPromptSources: () => [],
    extendResources: () => {},
    reload: async () => {},
  };
}

function seedHistoryMessages(history, modelId) {
  if (!Array.isArray(history) || history.length === 0) return [];
  const out = [];
  const now = Date.now();
  for (let i = 0; i < history.length; i++) {
    const h = history[i];
    if (!h || typeof h.content !== "string" || !h.content.trim()) continue;
    if (h.role === "user") {
      out.push({
        role: "user",
        content: [{ type: "text", text: h.content }],
        timestamp: now + i,
      });
    } else if (h.role === "assistant") {
      out.push({
        role: "assistant",
        content: [{ type: "text", text: h.content }],
        api: "openai-completions",
        provider: "custom-openai",
        model: modelId,
        usage: {
          input: 0,
          output: 0,
          cacheRead: 0,
          cacheWrite: 0,
          totalTokens: 0,
          cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
        },
        stopReason: "stop",
        timestamp: now + i,
      });
    }
  }
  return out;
}

function extractAssistantResult(messages) {
  if (!Array.isArray(messages)) return { text: "", thinking: "", finishReason: "", error: "" };
  const thinkingParts = [];
  for (const m of messages) {
    if (m?.role !== "assistant") continue;
    if (typeof m.reasoning_content === "string" && m.reasoning_content.trim()) {
      thinkingParts.push(m.reasoning_content.trim());
    }
    if (Array.isArray(m.content)) {
      for (const b of m.content) {
        if (b?.type === "thinking") {
          const t = typeof b.thinking === "string" ? b.thinking : (typeof b.text === "string" ? b.text : "");
          if (t.trim()) thinkingParts.push(t.trim());
        }
      }
    }
  }
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (m?.role === "assistant") {
      const textParts = Array.isArray(m.content)
        ? m.content.filter((b) => b?.type === "text" && typeof b.text === "string").map((b) => b.text)
        : [];
      const text = textParts.join("").trim();
      const thinking = thinkingParts.join("\n\n").trim();
      // Preserve length as a completion outcome so callers can retry truncated output.
      const finishReason = m.stopReason || "";
      const error = m.stopReason === "error" ? (m.errorMessage || "model request failed") : "";
      return { text, thinking, finishReason, error };
    }
  }
  return { text: "", thinking: "", finishReason: "", error: "" };
}

async function handleRun(req, res, body) {
  const stream = !!body.stream;
  const mc = body.model_config || {};
  if (!mc.base_url || !mc.model) {
    res.writeHead(400, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: false, error: "model_config.base_url and model are required" }));
    return;
  }

  const runID = String(body.run_id || "");
  const callbackUrl = String(body.callback_url || "");
  const callbackToken = String(body.callback_token || "");
  const maxToolCalls = typeof body.max_turns === "number" && body.max_turns > 0 ? body.max_turns : 12;
  const extraParts = Array.isArray(body.extra_parts) ? body.extra_parts : [];

  const modelDef = buildDynamicModel(mc);
  const credentials = new InMemoryCredentialStore();
  const modelRuntime = await ModelRuntime.create({
    credentials,
    modelsPath: null,
    allowModelNetwork: false,
    refreshOnCreate: false,
  });
  const apiKey = String(mc.api_key || "no-key");
  modelRuntime.registerProvider("custom-openai", {
    baseUrl: modelDef.baseUrl,
    apiKey,
    api: "openai-completions",
    models: [
      {
        id: modelDef.id,
        name: modelDef.name,
        reasoning: modelDef.reasoning,
        input: modelDef.input,
        cost: modelDef.cost,
        contextWindow: modelDef.contextWindow,
        maxTokens: modelDef.maxTokens,
        compat: modelDef.compat,
      },
    ],
  });
  await modelRuntime.setRuntimeApiKey("custom-openai", apiKey);
  const registered = modelRuntime.getModel("custom-openai", modelDef.id);
  const model = registered ? { ...registered, samplingParams: modelDef.samplingParams } : modelDef;

  let toolCallsCount = 0;
  const customTools = (Array.isArray(body.tools) ? body.tools : []).map((t) =>
    defineTool({
      name: t.name,
      label: t.name,
      description: t.description || t.name,
      parameters: t.parameters || { type: "object", properties: {} },
      execute: async (toolCallId, params, signal) => {
        if (toolCallsCount >= maxToolCalls) {
          return {
            content: [{ type: "text", text: JSON.stringify({ error: "已达到最大工具调用次数，请根据已收集到的信息直接输出最终答复。" }) }],
            details: {},
            isError: true,
          };
        }
        toolCallsCount++;
        const { status, text } = await postToolCallback(callbackUrl, callbackToken, {
          run_id: runID,
          tool_call_id: toolCallId,
          name: t.name,
          arguments: params ?? {},
        }, signal);
        if (status < 200 || status >= 300) {
          return {
            content: [{ type: "text", text: text || `tool callback HTTP ${status}` }],
            details: {},
            isError: true,
          };
        }
        return {
          content: [{ type: "text", text }],
          details: {},
        };
      },
    }),
  );

  // Inject non-image attachment parts (e.g. OpenAI input file/pdf parts) onto the current user turn if supplied.
  const extensionFactories = [];
  if (extraParts.length > 0) {
    let injected = false;
    extensionFactories.push((pi) => {
      pi.on("before_provider_request", (payload) => {
        if (injected || !payload || !Array.isArray(payload.messages)) return payload;
        const cloned = { ...payload, messages: [...payload.messages] };
        for (let i = cloned.messages.length - 1; i >= 0; i--) {
          if (cloned.messages[i]?.role === "user") {
            const cur = cloned.messages[i];
            const parts = Array.isArray(cur.content)
              ? [...cur.content]
              : [{ type: "text", text: String(cur.content || "") }];
            parts.push(...extraParts);
            cloned.messages[i] = { ...cur, content: parts };
            injected = true;
            break;
          }
        }
        return cloned;
      });
    });
  }

  const resourceLoader = createInlineResourceLoader(String(body.system_prompt || ""), extensionFactories);
  const sessionManager = SessionManager.inMemory();
  for (const msg of seedHistoryMessages(body.history, model.id)) {
    sessionManager.appendMessage(msg);
  }
  const { session } = await createAgentSession({
    cwd: process.cwd(),
    model,
    thinkingLevel: mc.no_thinking ? "off" : "low",
    modelRuntime,
    resourceLoader,
    noTools: "builtin",
    customTools,
    sessionManager,
    settingsManager: SettingsManager.inMemory({
      compaction: { enabled: false },
      retry: { enabled: false },
    }),
  });

  const abortOnClose = () => {
    try {
      session.abort?.();
    } catch {}
  };
  res.on("close", abortOnClose);
  const emit = (obj) => {
    if (!res.writableEnded && !res.destroyed) res.write(JSON.stringify(obj) + "\n");
  };
  let unsub;

  try {
    if (res.destroyed) return;
    if (stream && !res.writableEnded) {
      res.writeHead(200, {
        "content-type": "application/x-ndjson; charset=utf-8",
        "cache-control": "no-cache",
      });
      res.flushHeaders();
      unsub = session.subscribe((ev) => {
        if (ev?.type === "message_update") {
          const ae = ev.assistantMessageEvent;
          if (ae?.type === "thinking_delta" && ae.delta) emit({ type: "thinking_delta", delta: String(ae.delta) });
          if (ae?.type === "text_delta" && ae.delta) emit({ type: "text_delta", delta: String(ae.delta) });
        } else if (ev?.type === "tool_execution_start") {
          emit({ type: "tool_start", name: String(ev.toolName || ""), args: ev.args || {} });
        } else if (ev?.type === "tool_execution_end") {
          emit({ type: "tool_end", name: String(ev.toolName || ""), is_error: !!ev.isError });
        }
      });
    }
    const projected = typeof sessionManager.buildSessionProjection === "function"
      ? sessionManager.buildSessionProjection()
      : sessionManager.buildSessionContext();
    if (projected?.messages?.length > 0) {
      session.agent.state.messages = projected.messages;
    }
    const images = Array.isArray(body.images)
      ? body.images
          .filter((img) => img && typeof img.data === "string" && typeof img.mimeType === "string")
          .map((img) => ({ type: "image", data: img.data, mimeType: img.mimeType }))
      : undefined;

    await session.prompt(String(body.prompt || ""), {
      expandPromptTemplates: false,
      images: images && images.length > 0 ? images : undefined,
    });

    const out = extractAssistantResult(session.agent.state.messages);
    if (stream) {
      emit({
        type: "result",
        ok: !out.error,
        error: out.error || "",
        text: out.text,
        thinking: out.thinking,
        finish_reason: out.finishReason,
        tool_calls_count: toolCallsCount,
      });
      if (!res.writableEnded && !res.destroyed) res.end();
      return;
    }
    if (out.error) {
      res.writeHead(502, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: false, error: out.error, tool_calls_count: toolCallsCount }));
      return;
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({
      ok: true,
      text: out.text,
      thinking: out.thinking,
      finish_reason: out.finishReason,
      tool_calls_count: toolCallsCount,
    }));
  } catch (err) {
    if (!stream || !res.headersSent) throw err;
    emit({ type: "result", ok: false, error: String(err?.message || err || "pi agent failed"), tool_calls_count: toolCallsCount });
    if (!res.writableEnded && !res.destroyed) res.end();
  } finally {
    unsub?.();
    res.off("close", abortOnClose);
    try {
      session.dispose();
    } catch {}
  }
}

const server = http.createServer(async (req, res) => {
  if (!validToken(req.headers["x-sidecar-token"])) {
    res.writeHead(401, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: false, error: "unauthorized" }));
    return;
  }
  if (req.method === "GET" && req.url === "/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.method === "POST" && req.url === "/run") {
    try {
      const body = await readJsonBody(req);
      await handleRun(req, res, body);
    } catch (err) {
      if (!res.headersSent) {
        res.writeHead(500, { "content-type": "application/json" });
        res.end(JSON.stringify({ ok: false, error: String(err?.message || err) }));
      }
    }
    return;
  }
  res.writeHead(404, { "content-type": "application/json" });
  res.end(JSON.stringify({ ok: false, error: "not found" }));
});

const port = Number(process.env.PI_SIDECAR_PORT || 0);
server.listen(port, "127.0.0.1", () => {
  const addr = server.address();
  const actualPort = typeof addr === "object" && addr ? addr.port : port;
  process.stdout.write(`PI_SIDECAR_READY ${JSON.stringify({ port: actualPort, pid: process.pid })}\n`);
});

const shutdown = () => {
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 1500).unref();
};
process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);
