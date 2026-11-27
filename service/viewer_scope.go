package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/storage"
)

var ErrViewerAuthRequired = errors.New("当前登录人没有有效的飞书个人授权，不能读取受权限保护的清单，请重新授权")
var ErrViewerDataUnavailable = errors.New("无法验证当前登录人在飞书多维表格中的数据权限；为保护数据，已拒绝读取")
var ErrViewerSyncBusy = fmt.Errorf("%w：飞书数据量较大或暂未就绪", ErrViewerDataUnavailable)

// Two-stage freshness: fast stale-while-revalidate at two minutes; after
// thirty minutes failed checks keep the SAME user's last verified snapshot,
// with a clear degraded status and throttled administrator notification.
// Unknown Feishu permission changes cannot be detected during an outage.
const (
	viewerScopeTTL           = 2 * time.Minute
	viewerScopeWarnAge       = 30 * time.Minute
	viewerScopeRetryDelay    = 30 * time.Second
	viewerScopeAlertInterval = time.Hour
	viewerFirstPageWait      = 4 * time.Second
	viewerVisWait            = 2500 * time.Millisecond
)

type viewerScopeKey struct {
	OpenID string
	ListID string
}
type viewerScopeEntry struct {
	Source      string
	Auth        [32]byte
	Until       time.Time // soft freshness deadline (not access expiry)
	NextAttempt time.Time
	FailCount   int
	LastError   string // sanitized, never contains raw Feishu response
	Cache       *model.ListCache
}

func viewerScopeRetryBackoff(fails int) time.Duration {
	switch {
	case fails <= 1:
		return viewerScopeRetryDelay
	case fails == 2:
		return 2 * time.Minute
	default:
		return 5 * time.Minute
	}
}

func viewerScopeErrorReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "飞书接口请求超时"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "飞书接口请求超时"
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "1254607") || strings.Contains(low, "data not ready"):
		return "飞书数据计算未就绪 (1254607)"
	case strings.Contains(low, "context deadline exceeded") || strings.Contains(low, "timeout"):
		return "飞书接口请求超时"
	case strings.Contains(low, "502") || strings.Contains(low, "503") || strings.Contains(low, "504") || strings.Contains(low, "unavailable"):
		return "飞书服务暂不可用"
	default:
		return "飞书同步临时异常"
	}
}

type viewerScopeCall struct {
	Done      chan struct{}
	FirstPage chan struct{}
	firstOnce sync.Once
	Err       error
}

func (c *viewerScopeCall) markFirstPage() {
	if c != nil && c.FirstPage != nil {
		c.firstOnce.Do(func() { close(c.FirstPage) })
	}
}

type viewerListVisEntry struct {
	Source      string
	Auth        [32]byte
	VerifiedAt  time.Time
	Until       time.Time
	NextAttempt time.Time
}

// field names and values originate only from Feishu's user-scoped response;
// the shared administrator snapshot is never used as input.
func cloneViewerScopeData(c *model.ListCache) *model.ListCache {
	if c == nil {
		return nil
	}
	out := *c
	out.Fields = make([]model.ListField, len(c.Fields))
	for i, f := range c.Fields {
		if f.Multiple != nil {
			m := *f.Multiple
			f.Multiple = &m
		}
		f.Options = append([]string(nil), f.Options...)
		out.Fields[i] = f
	}
	out.Records = make([]model.ListRecord, len(c.Records))
	for i, rec := range c.Records {
		cp := rec
		cp.Fields = make(map[string]string, len(rec.Fields))
		for k, v := range rec.Fields {
			cp.Fields[k] = v
		}
		cp.Links = make(map[string]string, len(rec.Links))
		for k, v := range rec.Links {
			cp.Links[k] = v
		}
		cp.LinkIDs = make(map[string][]string, len(rec.LinkIDs))
		for k, v := range rec.LinkIDs {
			cp.LinkIDs[k] = append([]string(nil), v...)
		}
		cp.UserIDs = make(map[string][]string, len(rec.UserIDs))
		for k, v := range rec.UserIDs {
			cp.UserIDs[k] = append([]string(nil), v...)
		}
		cp.Images = make(map[string][]model.ListImage, len(rec.Images))
		for k, v := range rec.Images {
			cp.Images[k] = append([]model.ListImage(nil), v...)
		}
		out.Records[i] = cp
	}
	return &out
}
func viewerScopeAuthFingerprint(a *model.FeishuUserAuth) [32]byte {
	if a == nil {
		return [32]byte{}
	}
	// OAuth token rotation is not an ACL change; a new explicit authorization is.
	return sha256.Sum256([]byte(a.OpenID + "\x00" + a.AuthorizedAt.UTC().Format(time.RFC3339Nano)))
}
func viewerScopeSource(def *model.ListDef) string {
	return def.AppToken + "\x00" + def.TableID + "\x00" + def.ViewID
}

// InvalidateViewerScope removes one user's cached verification for a list.
// This must be called on user action and whenever the app controls permission changes.
// External Feishu grants can change asynchronously; strict real-time revocation requires
// revalidation on every request instead of accepting this TTL.
func (s *WorkbenchService) ViewerScopeMockMode() bool { return s.cfg.Snapshot().Server.Mock }

func (s *WorkbenchService) InvalidateViewerScope(openID, listID string) {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if s.viewerScopeEpoch == nil {
		s.viewerScopeEpoch = map[viewerScopeKey]uint64{}
	}
	keys := map[viewerScopeKey]bool{}
	for k := range s.viewerScopes {
		keys[k] = true
	}
	for k := range s.viewerLoads {
		keys[k] = true
	}
	for k := range s.viewerListVisible {
		keys[k] = true
	}
	for k := range s.viewerListLoads {
		keys[k] = true
	}
	for k := range keys {
		if (openID == "" || k.OpenID == openID) && (listID == "" || k.ListID == listID) {
			delete(s.viewerScopes, k)
			delete(s.viewerListVisible, k)
			s.viewerScopeEpoch[k]++
			delete(s.viewerScopeDenied, k)
			delete(s.viewerAlertSent, k)
		}
	}
	_ = s.store.DeleteViewerCache(openID, listID)
	_ = s.store.DeleteViewerVisibility(openID, listID)
}

// ViewerScopeRefreshing lets the UI distinguish in-flight validation from an
// already completed refresh; it does not reveal other users' data.
func (s *WorkbenchService) ViewerScopeRefreshing(openID, listID string) bool {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	return s.viewerLoads[viewerScopeKey{OpenID: openID, ListID: listID}] != nil
}

// RequestViewerScopeRefresh asks the next read to revalidate in the background,
// without destroying the last verified personal snapshot on a transient error.
func (s *WorkbenchService) RequestViewerScopeRefresh(openID, listID string) {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	key := viewerScopeKey{OpenID: openID, ListID: listID}
	if e, ok := s.viewerScopes[key]; ok {
		e.Until = time.Time{}
		e.NextAttempt = time.Time{}
		s.viewerScopes[key] = e
	}
}

// ListDataForViewer never uses a different person's cache or tenant token.
// Normal reads return a verified user snapshot instantly after the first success;
// a single background fetch refreshes it after 2m. After 30m without successful
// validation, transient failures preserve the old user snapshot and alert admins.
// force=true requests a fresh verification and never falls back to stale data.
func (s *WorkbenchService) ListDataForViewer(listID, openID string, systemAdmin, force bool) (*model.ListCache, error) {
	_ = systemAdmin
	if openID == "" {
		return nil, ErrViewerAuthRequired
	}
	def := s.store.GetListDef(listID)
	if def == nil {
		return nil, ErrListNotFound
	}
	if s.cfg.Snapshot().Server.Mock {
		c, _, err := s.ListData(listID)
		return c, err
	}
	if strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
		return nil, ErrListNotFound
	}
	auth := s.personalAuth(openID)
	if auth == nil || (auth.AccessToken == "" && auth.RefreshToken == "") || (auth.OpenID != "" && auth.OpenID != openID) {
		// Missing/revoked OAuth identity is NOT a temporary network failure.
		s.InvalidateViewerScope(openID, listID)
		return nil, ErrViewerAuthRequired
	}
	source, keyAuth := viewerScopeSource(def), viewerScopeAuthFingerprint(auth)
	key := viewerScopeKey{OpenID: openID, ListID: listID}
	diskChecked := force
	for {
		now := time.Now()
		s.viewerMu.Lock()
		entry, has := s.viewerScopes[key]
		if has && (entry.Source != source || entry.Auth != keyAuth) {
			delete(s.viewerScopes, key)
			if s.viewerScopeEpoch == nil {
				s.viewerScopeEpoch = map[viewerScopeKey]uint64{}
			}
			s.viewerScopeEpoch[key]++
			delete(s.viewerScopeDenied, key)
			has = false
		}
		if deniedUntil := s.viewerScopeDenied[key]; now.Before(deniedUntil) {
			s.viewerMu.Unlock()
			return nil, ErrViewerDataUnavailable
		}
		if !force && (!has || entry.Cache == nil) && !diskChecked {
			epochBeforeDisk := s.viewerScopeEpoch[key]
			s.viewerMu.Unlock()
			diskChecked = true
			if persisted, err := s.store.LoadViewerCache(openID, listID); err == nil && persisted != nil &&
				persisted.Source == source && persisted.Auth == keyAuth && persisted.Cache != nil && !persisted.Cache.Partial {
				s.viewerMu.Lock()
				if s.viewerScopeEpoch[key] == epochBeforeDisk && !now.Before(s.viewerScopeDenied[key]) {
					if _, already := s.viewerScopes[key]; !already {
						if s.viewerScopes == nil {
							s.viewerScopes = map[viewerScopeKey]viewerScopeEntry{}
						}
						s.viewerScopes[key] = viewerScopeEntry{
							Source: source, Auth: keyAuth, Until: persisted.Until, Cache: cloneViewerScopeData(persisted.Cache),
						}
					}
				}
				s.viewerMu.Unlock()
			}
			continue
		}
		if !force && has && entry.Cache != nil {
			view := viewerScopeView(entry, now)
			if !now.Before(entry.Until) && !now.Before(entry.NextAttempt) && s.viewerLoads[key] == nil {
				c := &viewerScopeCall{Done: make(chan struct{}), FirstPage: make(chan struct{})}
				if s.viewerLoads == nil {
					s.viewerLoads = map[viewerScopeKey]*viewerScopeCall{}
				}
				s.viewerLoads[key] = c
				epoch := s.viewerScopeEpoch[key]
				// Refresh must not block navigation or the next list's read.
				go s.fetchAndStoreViewerScope(key, source, keyAuth, epoch, false, c)
			}
			s.viewerMu.Unlock()
			return view, nil
		}
		if c := s.viewerLoads[key]; c != nil {
			s.viewerMu.Unlock()
			if !force && c.FirstPage != nil {
				select {
				case <-c.FirstPage:
					s.viewerMu.Lock()
					if ent, ok := s.viewerScopes[key]; ok && ent.Source == source && ent.Auth == keyAuth && ent.Cache != nil {
						view := viewerScopeView(ent, time.Now())
						s.viewerMu.Unlock()
						return view, nil
					}
					s.viewerMu.Unlock()
					<-c.Done
					if c.Err != nil {
						return nil, c.Err
					}
					continue
				case <-c.Done:
					if c.Err != nil {
						return nil, c.Err
					}
					continue
				case <-time.After(viewerFirstPageWait):
					return &model.ListCache{Fields: []model.ListField{}, Records: []model.ListRecord{}, Partial: true}, nil
				}
			}
			<-c.Done
			if c.Err != nil {
				// Forced diagnostics may not take an existing stale result as success.
				return nil, c.Err
			}
			continue
		}
		// No verified snapshot or a forced diagnostic: start fetch.
		if s.viewerLoads == nil {
			s.viewerLoads = map[viewerScopeKey]*viewerScopeCall{}
		}
		c := &viewerScopeCall{Done: make(chan struct{}), FirstPage: make(chan struct{})}
		s.viewerLoads[key] = c
		epoch := s.viewerScopeEpoch[key]
		s.viewerMu.Unlock()
		if force {
			fresh, err := s.fetchAndStoreViewerScope(key, source, keyAuth, epoch, true, c)
			if err != nil {
				return nil, err
			}
			return cloneViewerScopeData(fresh), nil
		}
		go s.fetchAndStoreViewerScope(key, source, keyAuth, epoch, false, c)
		select {
		case <-c.FirstPage:
			s.viewerMu.Lock()
			if ent, ok := s.viewerScopes[key]; ok && ent.Source == source && ent.Auth == keyAuth && ent.Cache != nil {
				view := viewerScopeView(ent, time.Now())
				s.viewerMu.Unlock()
				return view, nil
			}
			s.viewerMu.Unlock()
			<-c.Done
			if c.Err != nil {
				return nil, c.Err
			}
			continue
		case <-c.Done:
			if c.Err != nil {
				return nil, c.Err
			}
			continue
		case <-time.After(viewerFirstPageWait):
			return &model.ListCache{Fields: []model.ListField{}, Records: []model.ListRecord{}, Partial: true}, nil
		}
	}
}

func viewerScopeView(entry viewerScopeEntry, now time.Time) *model.ListCache {
	c := cloneViewerScopeData(entry.Cache)
	if c == nil {
		return nil
	}
	if entry.LastError != "" && c.Partial {
		c.LastError = "飞书数据量较大，仅完成部分分页同步，可稍后点击「手工同步」补全"
		return c
	}
	if now.After(entry.Until) {
		if entry.LastError == "sync_delayed" {
			c.LastError = "飞书大表同步延迟（表访问权限已验证有效），当前展示此前本人缓存"
		} else if now.Sub(c.LastSyncedAt) > viewerScopeWarnAge {
			c.LastError = "权限超过30分钟未成功验证，当前显示此前本人获授权的缓存，请管理员核查"
		} else if entry.LastError != "" {
			c.LastError = "权限后台刷新暂时失败，当前展示本人此前获授权的缓存"
		}
	}
	return c
}

// fetchAndStoreViewerScope runs a progressive user_access_token query:
// uses revision skip & type=1002 row-level delta search when prior cache exists,
// or falls back to page-by-page streaming while exposing page 1 immediately.
func (s *WorkbenchService) fetchAndStoreViewerScope(key viewerScopeKey, source string, authKey [32]byte, epoch uint64, force bool, call *viewerScopeCall) (*model.ListCache, error) {
	def := s.store.GetListDef(key.ListID)
	var prevCache *model.ListCache
	if !force {
		s.viewerMu.Lock()
		if cur, ok := s.viewerScopes[key]; ok && cur.Source == source && cur.Auth == authKey && cur.Cache != nil && !cur.Cache.Partial {
			prevCache = cloneViewerScopeData(cur.Cache)
		}
		s.viewerMu.Unlock()
	}
	var rev int64
	var fields []model.ListField
	var records []model.ListRecord
	var partialFields []model.ListField
	var partialRecords []model.ListRecord
	var fetchErr error
	var actorClient *feishu.Client
	if def == nil || viewerScopeSource(def) != source {
		fetchErr = ErrListNotFound
	} else {
		var authErr error
		actorClient, authErr = s.actorClientFor(key.OpenID)
		if authErr != nil {
			fetchErr = authErr
		} else {
			pageSize := 200
			if prevCache != nil {
				pageSize = 500
			}
			rev, _, fields, records, fetchErr = feishu.NewBitableService(actorClient, s.cfg).FetchGenericTableIncrementalStream(def.AppToken, def.TableID, def.ViewID, prevCache, pageSize, func(f []model.ListField, recs []model.ListRecord, hasMore bool) {
				partialFields = f
				partialRecords = recs
				if hasMore {
					now := time.Now()
					part := &model.ListCache{Fields: f, Records: recs, Partial: true, LastSyncedAt: now}
					s.viewerMu.Lock()
					if s.viewerScopeEpoch[key] == epoch {
						if s.viewerScopes == nil {
							s.viewerScopes = map[viewerScopeKey]viewerScopeEntry{}
						}
						s.viewerScopes[key] = viewerScopeEntry{
							Source: source, Auth: authKey, Until: now.Add(viewerScopeTTL), NextAttempt: now.Add(viewerScopeTTL), Cache: cloneViewerScopeData(part),
						}
						delete(s.viewerScopeDenied, key)
					}
					s.viewerMu.Unlock()
					call.markFirstPage()
				}
			})
		}
		if fetchErr == nil && fields == nil {
			fetchErr = ErrViewerDataUnavailable
		}
	}
	if fetchErr == nil {
		after := s.personalAuth(key.OpenID)
		if after == nil || (after.OpenID != "" && after.OpenID != key.OpenID) || viewerScopeAuthFingerprint(after) != authKey {
			fetchErr = ErrViewerAuthRequired
		}
	}
	authMissing := errors.Is(fetchErr, ErrViewerAuthRequired) || errors.Is(fetchErr, feishu.ErrUserAuthRequired) || errors.Is(fetchErr, feishu.ErrUserAuthExpired)
	denied := !authMissing && viewerScopeExplicitDenial(fetchErr)
	probeOK := false
	if fetchErr != nil && !authMissing && !denied && !force && len(partialFields) == 0 && prevCache != nil && actorClient != nil && def != nil && viewerScopeSource(def) == source {
		probeErr := feishu.NewBitableService(actorClient, s.cfg).CheckGenericTableAccess(def.AppToken, def.TableID, def.ViewID)
		if probeErr == nil {
			probeOK = true
		} else if errors.Is(probeErr, ErrViewerAuthRequired) || errors.Is(probeErr, feishu.ErrUserAuthRequired) || errors.Is(probeErr, feishu.ErrUserAuthExpired) {
			authMissing = true
		} else if viewerScopeExplicitDenial(probeErr) {
			denied = true
		}
	}
	now := time.Now()
	fresh := &model.ListCache{Revision: rev, Fields: fields, Records: records, Partial: false, LastSyncedAt: now}
	alert := false
	var alertReason string
	var staleAge time.Duration
	var persistEntry *storage.PersistedViewerCache
	wipeDisk := false
	saveVis := false
	s.viewerMu.Lock()
	delete(s.viewerLoads, key)
	stale, had := s.viewerScopes[key]
	validEpoch := s.viewerScopeEpoch[key] == epoch
	if validEpoch {
		switch {
		case fetchErr == nil:
			if s.viewerScopes == nil {
				s.viewerScopes = map[viewerScopeKey]viewerScopeEntry{}
			}
			stored := cloneViewerScopeData(fresh)
			s.viewerScopes[key] = viewerScopeEntry{Source: source, Auth: authKey, Until: now.Add(viewerScopeTTL), NextAttempt: now.Add(viewerScopeTTL), Cache: stored}
			if s.viewerListVisible == nil {
				s.viewerListVisible = map[viewerScopeKey]viewerListVisEntry{}
			}
			s.viewerListVisible[key] = viewerListVisEntry{Source: source, Auth: authKey, VerifiedAt: now, Until: now.Add(viewerScopeTTL), NextAttempt: now.Add(viewerScopeTTL)}
			delete(s.viewerScopeDenied, key)
			delete(s.viewerAlertSent, key)
			persistEntry = &storage.PersistedViewerCache{
				OpenID: key.OpenID, ListID: key.ListID, Source: source, Auth: authKey, Until: now.Add(viewerScopeTTL), Cache: cloneViewerScopeData(fresh),
			}
		case authMissing:
			delete(s.viewerScopes, key)
			delete(s.viewerListVisible, key)
			wipeDisk = true
		case denied:
			// 403 / protected missing resource are explicit rejection.
			delete(s.viewerScopes, key)
			delete(s.viewerListVisible, key)
			wipeDisk = true
			if s.viewerScopeDenied == nil {
				s.viewerScopeDenied = map[viewerScopeKey]time.Time{}
			}
			s.viewerScopeDenied[key] = now.Add(viewerScopeRetryDelay)
		case len(partialFields) > 0 && len(partialRecords) > 0:
			part := &model.ListCache{Fields: partialFields, Records: partialRecords, Partial: true, LastSyncedAt: now}
			if s.viewerScopes == nil {
				s.viewerScopes = map[viewerScopeKey]viewerScopeEntry{}
			}
			s.viewerScopes[key] = viewerScopeEntry{
				Source: source, Auth: authKey, Until: now.Add(viewerScopeRetryDelay), NextAttempt: now.Add(viewerScopeRetryDelay), LastError: "partial", Cache: cloneViewerScopeData(part),
			}
		case had && stale.Source == source && stale.Auth == authKey && stale.Cache != nil:
			stale.FailCount++
			stale.NextAttempt = now.Add(viewerScopeRetryBackoff(stale.FailCount))
			if probeOK {
				stale.LastError = "sync_delayed"
				if s.viewerListVisible == nil {
					s.viewerListVisible = map[viewerScopeKey]viewerListVisEntry{}
				}
				s.viewerListVisible[key] = viewerListVisEntry{Source: source, Auth: authKey, VerifiedAt: now, Until: now.Add(viewerScopeTTL), NextAttempt: now.Add(viewerScopeTTL)}
				saveVis = true
			} else {
				stale.LastError = "temporary"
				staleAge = now.Sub(stale.Cache.LastSyncedAt)
				if staleAge >= viewerScopeWarnAge {
					if s.viewerAlertSent == nil {
						s.viewerAlertSent = map[viewerScopeKey]time.Time{}
					}
					if now.Sub(s.viewerAlertSent[key]) >= viewerScopeAlertInterval {
						s.viewerAlertSent[key] = now
						alert = true
						alertReason = viewerScopeErrorReason(fetchErr)
					}
				}
			}
			s.viewerScopes[key] = stale
		}
	}
	if fetchErr != nil {
		if authMissing {
			call.Err = ErrViewerAuthRequired
		} else if denied {
			call.Err = ErrViewerDataUnavailable
		} else {
			call.Err = ErrViewerSyncBusy
		}
	}
	if !validEpoch {
		call.Err = ErrViewerDataUnavailable
	}
	s.viewerMu.Unlock()
	if wipeDisk {
		s.viewerDiskMu.Lock()
		_ = s.store.DeleteViewerCache(key.OpenID, key.ListID)
		_ = s.store.DeleteViewerVisibility(key.OpenID, key.ListID)
		s.viewerDiskMu.Unlock()
	} else if persistEntry != nil {
		s.viewerDiskMu.Lock()
		_ = s.store.SaveViewerCache(key.OpenID, key.ListID, *persistEntry)
		s.viewerDiskMu.Unlock()
		s.persistViewerVisibility(key.OpenID)
	} else if saveVis {
		s.persistViewerVisibility(key.OpenID)
	}
	call.markFirstPage()
	close(call.Done)
	if alert {
		// Never send a message while holding viewerMu or actorMu.
		go s.sendViewerScopeAlertWithReason(key.OpenID, key.ListID, staleAge, alertReason)
	}
	if call.Err != nil {
		return nil, call.Err
	}
	return fresh, nil
}

// Feishu can return 403 or privacy-preserving 404 for revoked resources.
// A transient 429, 5xx or network failure is different: it may use the
// caller's previously verified snapshot (never a shared administrator cache).
func viewerScopeExplicitDenial(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrViewerAuthRequired) || errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired) ||
		errors.Is(err, ErrListNotFound) || feishu.IsPermissionError(err) || feishu.IsBitableNotFound(err) {
		return true
	}
	e := strings.ToLower(err.Error())
	for _, word := range []string{"permission denied", "permission forbidden", "access denied", "forbidden", "无权限", "权限不足", "没有权限", "无访问权限", "1254302", "1254040", "1254041", "1254042", "1254043", "1254044"} {
		if strings.Contains(e, word) {
			return true
		}
	}
	return false
}

// AllListItemsForViewer never exposes any records from the privileged shared cache.
// If one list cannot be authorized, fail the complete response rather than mix access scopes.
func (s *WorkbenchService) AllListItemsForViewer(openID string, systemAdmin bool) ([]ListItem, error) {
	if systemAdmin && s.cfg.Snapshot().Server.Mock {
		return s.AllListItems(), nil
	}
	defs := s.store.ListListDefs()
	caches := make([]*model.ListCache, len(defs))
	errs := make([]error, len(defs))
	var wg sync.WaitGroup
	for i, def := range defs {
		wg.Add(1)
		go func(idx int, id string) {
			defer wg.Done()
			caches[idx], errs[idx] = s.ListDataForViewer(id, openID, false, false)
		}(i, def.ID)
	}
	wg.Wait()
	out := []ListItem{}
	for i, def := range defs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		c := caches[i]
		tf := listTitleField(def, c.Fields)
		for idx, r := range c.Records {
			title := r.Fields[tf]
			if title == "" {
				title = fmt.Sprintf("%s #%d", def.Name, idx+1)
			}
			out = append(out, ListItem{ListID: def.ID, ListName: def.Name, RecordID: r.RecordID, Title: title, TitleField: tf, Seq: idx + 1})
		}
	}
	return out, nil
}

// VisibleListDefs limits returned definitions to lists the viewer can access
// in Feishu, hydrating persisted per-user visibility first so page reloads paint
// immediately while slow remote probes never stall fast tables.
func (s *WorkbenchService) VisibleListDefs(openID string, systemAdmin bool) ([]*model.ListDef, error) {
	if systemAdmin {
		return s.ListDefs(), nil
	}
	if !s.cfg.Snapshot().Server.Mock {
		s.hydrateViewerVisibility(openID)
	}
	defs := s.store.ListListDefs()
	errs := make([]error, len(defs))
	var wg sync.WaitGroup
	for i, d := range defs {
		wg.Add(1)
		go func(idx int, id string) {
			defer wg.Done()
			errs[idx] = s.checkListVisibility(id, openID)
		}(i, d.ID)
	}
	wg.Wait()
	out := []*model.ListDef{}
	for i, d := range defs {
		if err := errs[i]; err != nil {
			if errors.Is(err, ErrViewerAuthRequired) {
				return nil, err
			}
			continue
		}
		// Do not disclose the manager's original link or source tokens.
		copy := *d
		if !s.cfg.Snapshot().Server.Mock {
			copy.AppToken = ""
			copy.TableID = ""
			copy.ViewID = ""
			copy.SourceURL = ""
		}
		out = append(out, &copy)
	}
	return out, nil
}

func (s *WorkbenchService) hydrateViewerVisibility(openID string) {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return
	}
	auth := s.personalAuth(openID)
	if auth == nil || (auth.AccessToken == "" && auth.RefreshToken == "") || (auth.OpenID != "" && auth.OpenID != openID) {
		return
	}
	keyAuth := viewerScopeAuthFingerprint(auth)
	persisted, err := s.store.LoadViewerVisibility(openID)
	if err != nil || persisted == nil || len(persisted.Items) == 0 {
		return
	}
	defs := s.store.ListListDefs()
	defByID := make(map[string]*model.ListDef, len(defs))
	for _, d := range defs {
		defByID[d.ID] = d
	}
	now := time.Now()
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	if s.viewerListVisible == nil {
		s.viewerListVisible = map[viewerScopeKey]viewerListVisEntry{}
	}
	for listID, item := range persisted.Items {
		d := defByID[listID]
		if d == nil || viewerScopeSource(d) != item.Source || item.Auth != keyAuth {
			continue
		}
		key := viewerScopeKey{OpenID: openID, ListID: listID}
		if _, exists := s.viewerListVisible[key]; exists || now.Before(s.viewerScopeDenied[key]) {
			continue
		}
		s.viewerListVisible[key] = viewerListVisEntry{
			Source: item.Source, Auth: item.Auth, VerifiedAt: item.VerifiedAt, Until: item.Until,
		}
	}
}

func (s *WorkbenchService) persistViewerVisibility(openID string) {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return
	}
	s.viewerMu.Lock()
	items := make(map[string]storage.PersistedVisItem)
	for k, v := range s.viewerListVisible {
		if k.OpenID == openID {
			items[k.ListID] = storage.PersistedVisItem{
				ListID: k.ListID, Source: v.Source, Auth: v.Auth, VerifiedAt: v.VerifiedAt, Until: v.Until,
			}
		}
	}
	s.viewerMu.Unlock()
	s.viewerDiskMu.Lock()
	_ = s.store.SaveViewerVisibility(openID, items)
	s.viewerDiskMu.Unlock()
}

func (s *WorkbenchService) checkListVisibility(listID, openID string) error {
	if openID == "" {
		return ErrViewerAuthRequired
	}
	def := s.store.GetListDef(listID)
	if def == nil {
		return ErrListNotFound
	}
	if s.cfg.Snapshot().Server.Mock {
		return nil
	}
	auth := s.personalAuth(openID)
	if auth == nil || (auth.AccessToken == "" && auth.RefreshToken == "") || (auth.OpenID != "" && auth.OpenID != openID) {
		s.InvalidateViewerScope(openID, listID)
		return ErrViewerAuthRequired
	}
	if strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
		return ErrViewerDataUnavailable
	}
	source, keyAuth := viewerScopeSource(def), viewerScopeAuthFingerprint(auth)
	key := viewerScopeKey{OpenID: openID, ListID: listID}
	for {
		now := time.Now()
		s.viewerMu.Lock()
		if entry, has := s.viewerScopes[key]; has && entry.Source == source && entry.Auth == keyAuth && entry.Cache != nil && now.Before(entry.Until) {
			s.viewerMu.Unlock()
			return nil
		}
		if deniedUntil := s.viewerScopeDenied[key]; now.Before(deniedUntil) {
			s.viewerMu.Unlock()
			return ErrViewerDataUnavailable
		}
		if vis, has := s.viewerListVisible[key]; has {
			if vis.Source != source || vis.Auth != keyAuth {
				delete(s.viewerListVisible, key)
			} else if now.Before(vis.Until) {
				s.viewerMu.Unlock()
				return nil
			} else if now.Sub(vis.VerifiedAt) <= viewerScopeWarnAge {
				if now.After(vis.NextAttempt) && s.viewerListLoads[key] == nil {
					if s.viewerListLoads == nil {
						s.viewerListLoads = map[viewerScopeKey]*viewerScopeCall{}
					}
					c := &viewerScopeCall{Done: make(chan struct{})}
					s.viewerListLoads[key] = c
					epoch := s.viewerScopeEpoch[key]
					go func() { _ = s.fetchAndStoreListVisibility(key, source, keyAuth, epoch, c) }()
				}
				s.viewerMu.Unlock()
				return nil
			}
		}
		if c := s.viewerListLoads[key]; c != nil {
			s.viewerMu.Unlock()
			select {
			case <-c.Done:
				if c.Err != nil {
					return c.Err
				}
				continue
			case <-time.After(viewerVisWait):
				return ErrViewerDataUnavailable
			}
		}
		if s.viewerListLoads == nil {
			s.viewerListLoads = map[viewerScopeKey]*viewerScopeCall{}
		}
		c := &viewerScopeCall{Done: make(chan struct{})}
		s.viewerListLoads[key] = c
		epoch := s.viewerScopeEpoch[key]
		s.viewerMu.Unlock()
		go func() { _ = s.fetchAndStoreListVisibility(key, source, keyAuth, epoch, c) }()
		select {
		case <-c.Done:
			return c.Err
		case <-time.After(viewerVisWait):
			return ErrViewerDataUnavailable
		}
	}
}

func (s *WorkbenchService) fetchAndStoreListVisibility(key viewerScopeKey, source string, authKey [32]byte, epoch uint64, call *viewerScopeCall) error {
	def := s.store.GetListDef(key.ListID)
	var checkErr error
	if def == nil || viewerScopeSource(def) != source || strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
		checkErr = ErrListNotFound
	} else {
		actorClient, authErr := s.actorClientFor(key.OpenID)
		if authErr != nil {
			checkErr = authErr
		} else {
			checkErr = feishu.NewBitableService(actorClient, s.cfg).CheckGenericTableAccess(def.AppToken, def.TableID, def.ViewID)
		}
	}
	if checkErr == nil {
		after := s.personalAuth(key.OpenID)
		if after == nil || (after.OpenID != "" && after.OpenID != key.OpenID) || viewerScopeAuthFingerprint(after) != authKey {
			checkErr = ErrViewerAuthRequired
		}
	}
	authMissing := errors.Is(checkErr, ErrViewerAuthRequired) || errors.Is(checkErr, feishu.ErrUserAuthRequired) || errors.Is(checkErr, feishu.ErrUserAuthExpired)
	denied := !authMissing && viewerScopeExplicitDenial(checkErr)
	now := time.Now()
	wipeDisk := false
	saveVis := false
	s.viewerMu.Lock()
	delete(s.viewerListLoads, key)
	validEpoch := s.viewerScopeEpoch[key] == epoch
	if validEpoch {
		switch {
		case checkErr == nil:
			if s.viewerListVisible == nil {
				s.viewerListVisible = map[viewerScopeKey]viewerListVisEntry{}
			}
			s.viewerListVisible[key] = viewerListVisEntry{
				Source: source, Auth: authKey, VerifiedAt: now, Until: now.Add(viewerScopeTTL), NextAttempt: now.Add(viewerScopeTTL),
			}
			delete(s.viewerScopeDenied, key)
			saveVis = true
		case authMissing:
			delete(s.viewerListVisible, key)
			delete(s.viewerScopes, key)
			wipeDisk = true
		case denied:
			delete(s.viewerListVisible, key)
			delete(s.viewerScopes, key)
			if s.viewerScopeDenied == nil {
				s.viewerScopeDenied = map[viewerScopeKey]time.Time{}
			}
			s.viewerScopeDenied[key] = now.Add(viewerScopeRetryDelay)
			wipeDisk = true
		default:
			if vis, ok := s.viewerListVisible[key]; ok && vis.Source == source && vis.Auth == authKey {
				vis.NextAttempt = now.Add(viewerScopeRetryDelay)
				s.viewerListVisible[key] = vis
			}
		}
	}
	if checkErr != nil {
		if authMissing {
			call.Err = ErrViewerAuthRequired
		} else {
			call.Err = ErrViewerDataUnavailable
		}
	}
	if !validEpoch {
		call.Err = ErrViewerDataUnavailable
	}
	s.viewerMu.Unlock()
	if wipeDisk {
		s.viewerDiskMu.Lock()
		_ = s.store.DeleteViewerCache(key.OpenID, key.ListID)
		_ = s.store.DeleteViewerVisibility(key.OpenID, key.ListID)
		s.viewerDiskMu.Unlock()
	} else if saveVis {
		s.persistViewerVisibility(key.OpenID)
	}
	close(call.Done)
	return call.Err
}

// ViewerSourceSnapshotUnderActor must be called ONLY when the HTTP guard already
// holds the Feishu actorMu lock. It makes a fresh user-only request and never
// consults the shared privileged cache. Do not call ListDataForViewer here:
// that would attempt to acquire actorMu a second time and deadlock.
func (s *WorkbenchService) ViewerSourceSnapshotUnderActor(openID, listID string) (*model.ListCache, error) {
	if s.cfg.Snapshot().Server.Mock {
		c, _, err := s.ListData(listID)
		return c, err
	}
	def := s.store.GetListDef(listID)
	if def == nil || strings.TrimSpace(def.AppToken) == "" || strings.TrimSpace(def.TableID) == "" {
		return nil, ErrListNotFound
	}
	auth := s.client.GetUserAuth()
	if auth == nil || auth.OpenID != openID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return nil, ErrViewerAuthRequired
	}
	fields, records, err := s.bitableService.FetchGenericTable(def.AppToken, def.TableID, def.ViewID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrViewerDataUnavailable, err)
	}
	if fields == nil {
		return nil, ErrViewerDataUnavailable
	}
	return &model.ListCache{Fields: fields, Records: records, LastSyncedAt: time.Now()}, nil
}

// VerifySourcesUnderActor ensures selected source records are actually included
// in the current caller's Feishu-visible record collection before disclosure
// through task dispatch, thread binding or read/write operations.
func (s *WorkbenchService) VerifySourcesUnderActor(openID string, items []model.SourceItem) error {
	if len(items) == 0 {
		return nil
	}
	snapshots := map[string]*model.ListCache{}
	for _, item := range model.NormalizeSourceItems(items) {
		if snapshots[item.ListID] == nil {
			c, err := s.ViewerSourceSnapshotUnderActor(openID, item.ListID)
			if err != nil {
				return err
			}
			snapshots[item.ListID] = c
		}
		found := false
		for _, rec := range snapshots[item.ListID].Records {
			if rec.RecordID == item.RecordID {
				found = true
				break
			}
		}
		if !found {
			return ErrViewerDataUnavailable
		}
	}
	return nil
}

// ScopedSourceItemsUnderActor returns only the selected records and fields actually
// present in the authenticated user's Feishu API response. Never include values
// from the shared administrator cache when creating a group topic.
func (s *WorkbenchService) ScopedSourceItemsUnderActor(openID string, raw []model.SourceItem) ([]model.SourceItem, *model.Task, error) {
	items, brief, _, err := s.ScopedSourceItemsWithSnapshots(openID, raw)
	return items, brief, err
}

// ScopedSourceItemsWithSnapshots 返回调用人个人飞书权限范围内可见的条目、首条摘要和全部所选条目的快照。
// 仅保留个人令牌实时查询可见的字段、链接与附件，绝不读取管理员共享缓存。
func (s *WorkbenchService) ScopedSourceItemsWithSnapshots(openID string, raw []model.SourceItem) ([]model.SourceItem, *model.Task, []model.SnapshotItem, error) {
	items := model.NormalizeSourceItems(raw)
	if len(items) == 0 {
		return items, nil, nil, nil
	}
	visible := map[string]*model.ListCache{}
	var brief *model.Task
	snapshots := make([]model.SnapshotItem, 0, len(items))
	for i := range items {
		it := &items[i]
		def := s.store.GetListDef(it.ListID)
		if def == nil {
			return nil, nil, nil, ErrListNotFound
		}
		c := visible[it.ListID]
		if c == nil {
			var err error
			c, err = s.ViewerSourceSnapshotUnderActor(openID, it.ListID)
			if err != nil {
				return nil, nil, nil, err
			}
			visible[it.ListID] = c
		}
		var rec *model.ListRecord
		seq := 0
		for n := range c.Records {
			if c.Records[n].RecordID == it.RecordID {
				rec = &c.Records[n]
				seq = n + 1
				break
			}
		}
		if rec == nil {
			return nil, nil, nil, ErrViewerDataUnavailable
		}
		titleField := listTitleField(def, c.Fields)
		it.Title = rec.Fields[titleField]
		if it.Title == "" {
			it.Title = fmt.Sprintf("%s #%d", def.Name, seq)
		}
		allowedFields := map[string]bool{}
		for _, field := range c.Fields {
			allowedFields[field.Name] = true
		}
		snapItem := buildScopedSnapshotItem(def, rec, seq, it.Title, allowedFields, s.devCodeFromFields(def, rec.Fields, allowedFields))
		snapshots = append(snapshots, snapItem)
		if i == 0 {
			code := snapItem.Code
			if code == "" {
				code = fmt.Sprintf("%s #%d", def.Name, seq)
			}
			brief = &model.Task{
				ID: it.RecordID, BitableRecordID: it.RecordID,
				Code:   code,
				Title:  it.Title,
				Fields: map[string]interface{}{},
			}
			if allowedFields[def.AssigneeField] {
				brief.Assignee = rec.Fields[def.AssigneeField]
			}
			for key, val := range snapItem.Fields {
				brief.Fields[key] = val
			}
		}
	}
	return items, brief, snapshots, nil
}

func (s *WorkbenchService) devCodeFromFields(def *model.ListDef, fields map[string]string, allowed map[string]bool) string {
	if def == nil || def.Kind != model.ListKindDevelopment {
		return ""
	}
	codeField := strings.TrimSpace(s.cfg.Snapshot().Bitable.FieldMapping.Code)
	if codeField == "" || (allowed != nil && !allowed[codeField]) {
		return ""
	}
	return strings.TrimSpace(fields[codeField])
}

func buildScopedSnapshotItem(def *model.ListDef, rec *model.ListRecord, seq int, title string, allowedFields map[string]bool, code string) model.SnapshotItem {
	item := model.SnapshotItem{
		ListID:           def.ID,
		ListName:         def.Name,
		AppToken:         def.AppToken,
		TableID:          def.TableID,
		RecordID:         rec.RecordID,
		Seq:              seq,
		Code:             code,
		Title:            title,
		LastModifiedTime: rec.LastModifiedTime,
	}
	for k, v := range rec.Fields {
		if (allowedFields == nil || allowedFields[k]) && strings.TrimSpace(v) != "" {
			if item.Fields == nil {
				item.Fields = make(map[string]string)
			}
			item.Fields[k] = v
		}
	}
	for k, v := range rec.Links {
		if (allowedFields == nil || allowedFields[k]) && strings.TrimSpace(v) != "" {
			if item.Links == nil {
				item.Links = make(map[string]string)
			}
			item.Links[k] = v
		}
	}
	for k, imgs := range rec.Images {
		if (allowedFields == nil || allowedFields[k]) && len(imgs) > 0 {
			if item.Images == nil {
				item.Images = make(map[string][]model.ListImage)
			}
			item.Images[k] = slices.Clone(imgs)
		}
	}
	return item
}

// Prevent a slow remote request for one user from preventing service writes for everyone.
var _ sync.Locker = (*sync.Mutex)(nil)

// filterConversationSnapshot projects historical values through the same Feishu
// record and field scope used by the list endpoint, including for administrators.
func (s *WorkbenchService) filterConversationSnapshot(snap *model.ConversationSnapshot, openID string, systemAdmin bool) (*model.ConversationSnapshot, error) {
	type listScope struct {
		def        *model.ListDef
		titleField string
		fields     map[string]bool
		records    map[string]int
		cache      *model.ListCache
	}
	scopes := map[string]*listScope{}
	items := make([]model.SnapshotItem, 0, len(snap.Items))
	for _, item := range snap.Items {
		scope, loaded := scopes[item.ListID]
		if !loaded {
			def := s.store.GetListDef(item.ListID)
			if def == nil {
				continue
			}
			cache, err := s.ListDataForViewer(def.ID, openID, systemAdmin, true)
			if err != nil {
				return nil, err
			}
			if cache == nil {
				return nil, ErrViewerDataUnavailable
			}
			scope = &listScope{cache: cache, def: def, titleField: listTitleField(def, cache.Fields), fields: make(map[string]bool), records: make(map[string]int)}
			for _, field := range cache.Fields {
				scope.fields[field.Name] = true
			}
			for i, rec := range cache.Records {
				scope.records[rec.RecordID] = i + 1
			}
			scopes[def.ID] = scope
		}
		seq := scope.records[item.RecordID]
		if seq == 0 || item.AppToken != scope.def.AppToken || item.TableID != scope.def.TableID {
			continue
		}
		// The table schema can include fields omitted from this viewer's row.
		current := scope.cache.Records[seq-1]
		allowed := make(map[string]bool)
		for field := range scope.fields {
			_, value := current.Fields[field]
			if value || current.Links[field] != "" || len(current.Images[field]) > 0 {
				allowed[field] = true
			}
		}
		record := model.ListRecord{RecordID: item.RecordID, Fields: item.Fields, Links: item.Links, Images: item.Images, LastModifiedTime: item.LastModifiedTime}
		title := ""
		if allowed[scope.titleField] {
			title = item.Fields[scope.titleField]
		}
		visible := buildScopedSnapshotItem(scope.def, &record, seq, title, allowed, s.devCodeFromFields(scope.def, item.Fields, allowed))
		if !systemAdmin {
			visible.AppToken, visible.TableID = "", ""
		}
		items = append(items, visible)
	}
	snap.Items = items
	snap.ListID, snap.ListName, snap.AppToken, snap.TableID = "", "", "", ""
	if len(items) > 0 {
		first := items[0]
		snap.ListID, snap.ListName, snap.AppToken, snap.TableID = first.ListID, first.ListName, first.AppToken, first.TableID
	}
	return snap, nil
}
