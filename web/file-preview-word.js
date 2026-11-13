
window.addEventListener('message', async event => {
  if (event.source !== window.parent || !(event.data instanceof ArrayBuffer)) return;
  try {
    await docx.renderAsync(event.data, document.getElementById('document'), null, {
      renderAltChunks: false,
      useBase64URL: true,
    });
    parent.postMessage('word-preview-loaded', event.origin);
  } catch {
    parent.postMessage('word-preview-failed', event.origin);
  }
});
document.addEventListener('click', event => {
  if (event.target.closest('a')) event.preventDefault();
});
if (parent !== window) parent.postMessage('word-preview-ready', '*');
