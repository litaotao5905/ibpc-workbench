// The local edit revision protects the form while the server draft revision is
// an opaque concurrency token. Advancing one must never advance the other.
const ticketAssistant = {
  newId() {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 15) | 64;
    bytes[8] = (bytes[8] & 63) | 128;
    const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
    return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
  },

  createDraft(listId, projectId, userId, legacy) {
    return {
      listId,
      projectId,
      userId,
      id: '',
      serverRevision: 0,
      legacy,
      revision: 0,
      attachmentRevision: 0,
      fields: new Map(),
      manualFields: new Map(),
      history: [],
      request: null,
      failedTurn: null,
    };
  },

  acceptsServerVersion(draft, data) {
    return typeof data?.draft_id === 'string' && !!data.draft_id &&
      (!draft.id || data.draft_id === draft.id) &&
      Number.isSafeInteger(data.draft_revision) && data.draft_revision > draft.serverRevision;
  },

  payload(draft, message, values, manualFields) {
    const payload = {
      list_id: draft.listId,
      message,
      draft_revision: draft.serverRevision,
      current_fields: Object.fromEntries([...manualFields.keys()].map(name => [name, values[name]])),
    };
    if (draft.id) payload.draft_id = draft.id;
    return payload;
  },

  body(payload, files) {
    if (!files.length) return JSON.stringify(payload);
    const body = new FormData();
    body.set('payload', JSON.stringify(payload));
    for (const file of files) body.append('attachments', file);
    return body;
  },

  coverage(data) {
    if (data?.cached_preview) return '当前显示本机缓存，最多 200 条。历史完整性待核实';
    if (data?.partial === true) {
      const count = data.records?.length ?? 0;
      return count === 200 ? '清单仅同步前 200 条，历史尚未完整' : '清单历史尚未完整，已同步 ' + count + ' 条';
    }
    if (data?.partial === false && !data.syncing && !data.last_error) return '清单历史已完整同步';
    return '清单历史完整性待核实';
  },
};
