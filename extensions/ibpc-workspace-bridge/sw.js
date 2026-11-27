const host = 'com.ibpc.workbench.bridge';
const operations = new Set(['ping', 'list_roots', 'pick_root', 'remove_root', 'list_dir', 'read_file']);

chrome.runtime.onMessage.addListener((request, sender, sendResponse) => {
  if (!operations.has(request?.op) || sender.frameId !== 0 || !sender.url) return false;
  const url = new URL(sender.url);
  const local = ['localhost', '127.0.0.1'].includes(url.hostname);
  const remote = ['224g1j6892.zicp.fun', '192.168.3.171'].includes(url.hostname) &&
    ['18080', '18081'].includes(url.port);
  if (!['http:', 'https:'].includes(url.protocol) || !(local || remote)) return false;
  (async () => {
    try {
      sendResponse(await (request.op === 'pick_root'
        ? pickRoot(request)
        : chrome.runtime.sendNativeMessage(host, request)));
    } catch (error) {
      sendResponse(hostError(error.message || ''));
    }
  })();
  return true;
});

function hostError(message) {
  const code = /not found|not registered/i.test(message) ? 'HOST_NOT_INSTALLED'
    : /forbidden|access/i.test(message) ? 'HOST_FORBIDDEN' : 'HOST_DISCONNECTED';
  return { ok: false, code };
}

function pickRoot(request) {
  // Keep the worker alive while the native directory selector waits for the user.
  return new Promise(resolve => {
    const port = chrome.runtime.connectNative(host);
    const timeout = setTimeout(() => {
      resolve({ ok: false, code: 'TIMEOUT' });
      port.disconnect();
    }, 5 * 60 * 1000);
    port.onMessage.addListener(reply => {
      clearTimeout(timeout);
      resolve(reply);
      port.disconnect();
    });
    port.onDisconnect.addListener(() => {
      clearTimeout(timeout);
      resolve(hostError(chrome.runtime.lastError?.message || ''));
    });
    try {
      port.postMessage(request);
    } catch (error) {
      clearTimeout(timeout);
      port.disconnect();
      resolve(hostError(error.message || ''));
    }
  });
}
