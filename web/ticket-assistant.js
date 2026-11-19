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
      restorePending: false,
    };
  },

  draftKey(draft) {
    if (!draft.userId || draft.legacy) return '';
    return 'ibpc.ticket.draft.' + JSON.stringify([draft.userId, draft.projectId, draft.listId]);
  },

  recall(draft) {
    const key = this.draftKey(draft);
    if (!key) return '';
    try {
      return sessionStorage.getItem(key) || '';
    } catch (_) {
      return '';
    }
  },

  remember(draft, id = draft.id) {
    const key = this.draftKey(draft);
    if (!key) return;
    try {
      if (id) sessionStorage.setItem(key, id);
      else sessionStorage.removeItem(key);
    } catch (_) { /* The open drawer still works when browser storage is disabled. */ }
  },

  acceptsServerVersion(draft, data, allowCurrent = false) {
    return typeof data?.draft_id === 'string' && !!data.draft_id &&
      (!draft.id || data.draft_id === draft.id) &&
      Number.isSafeInteger(data.draft_revision) && data.draft_revision > 0 &&
      (data.draft_revision > draft.serverRevision || (allowCurrent && data.draft_revision === draft.serverRevision));
  },

  payload(draft, message, values, manualFields, clientTurnId = '') {
    const payload = {
      list_id: draft.listId,
      message,
      draft_revision: draft.serverRevision,
      current_fields: Object.fromEntries([...manualFields.keys()].map(name => [name, values[name]])),
    };
    if (draft.id) payload.draft_id = draft.id;
    if (clientTurnId) payload.client_turn_id = clientTurnId;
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
    const count = Array.isArray(data?.records) ? data.records.length : null;
    const synced = typeof data?.last_synced_at === 'string' && /^\d{4}-/.test(data.last_synced_at) &&
      !data.last_synced_at.startsWith('0001') && Number.isFinite(Date.parse(data.last_synced_at));
    if (count === 200) return '当前清单显示 200 条记录，历史完整性待核实';
    if (count !== null && synced && data.partial === false && !data.syncing && !data.last_error) {
      return '当前清单的可见记录已同步完成（' + count + ' 条）。项目知识覆盖范围待核实';
    }
    return '当前清单历史完整性待核实';
  },
};
