(() => {
  const channel = 'ibpc-local-bridge';
  const send = data => window.postMessage({ ...data, channel }, window.location.origin);
  window.addEventListener('message', async event => {
    const data = event.data;
    if (event.source !== window || event.origin !== window.location.origin || data?.channel !== channel ||
        data.type !== 'request' || typeof data.requestId !== 'string') return;
    let result;
    try {
      result = data.request?.op === 'probe'
        ? { ok: true }
        : await chrome.runtime.sendMessage(data.request);
    } catch {
      result = { ok: false, code: 'EXTENSION_DISCONNECTED' };
    }
    send({ type: 'response', requestId: data.requestId, result });
  });
  send({ type: 'ready' });
})();
