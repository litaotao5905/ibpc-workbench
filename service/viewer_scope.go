package service

import (
  "crypto/sha256"
  "errors"
  "fmt"
  "sync"
  "time"

  "ibpc-workbench/feishu"
  "ibpc-workbench/model"
)

var ErrViewerAuthRequired = errors.New("当前登录人没有有效的飞书个人授权，不能读取受权限保护的清单，请重新授权")
var ErrViewerDataUnavailable = errors.New("无法验证当前登录人在飞书多维表格中的数据权限；为保护数据，已拒绝读取")

// viewerScopeTTL: non-administrators never use the administrator's shared cache.
// This caches successful Feishu user-access-token results, NOT arbitrary role rules.
// Revocations can take up to this TTL to be reflected unless explicitly invalidated.
const viewerScopeTTL = 2 * time.Minute

type viewerScopeKey struct {
  OpenID string
  ListID string
}
type viewerScopeEntry struct {
  Source string
  Auth [32]byte
  Until time.Time
  Cache *model.ListCache
}
type viewerScopeCall struct {
  Done chan struct{}
}

// field names and values originate only from Feishu's user-scoped response;
// the shared administrator snapshot is never used as input.
func cloneViewerScopeData(c *model.ListCache) *model.ListCache {
  if c == nil {return nil}
  out := *c
  out.Fields = make([]model.ListField,len(c.Fields))
  for i, f := range c.Fields {
    f.Options = append([]string(nil),f.Options...)
    out.Fields[i]=f
  }
  out.Records = make([]model.ListRecord,len(c.Records))
  for i, rec := range c.Records {
    cp:=rec
    cp.Fields=make(map[string]string,len(rec.Fields))
    for k,v:=range rec.Fields{cp.Fields[k]=v}
    cp.Links=make(map[string]string,len(rec.Links))
    for k,v:=range rec.Links{cp.Links[k]=v}
    cp.LinkIDs=make(map[string][]string,len(rec.LinkIDs))
    for k,v:=range rec.LinkIDs{cp.LinkIDs[k]=append([]string(nil),v...)}
    cp.Images=make(map[string][]model.ListImage,len(rec.Images))
    for k,v:=range rec.Images{cp.Images[k]=append([]model.ListImage(nil),v...)}
    out.Records[i]=cp
  }
  return &out
}
func viewerScopeAuthFingerprint(a *model.FeishuUserAuth) [32]byte {
 if a==nil{return [32]byte{}}
 return sha256.Sum256([]byte(a.AccessToken+"\x00"+a.RefreshToken+"\x00"+a.AuthorizedAt.UTC().Format(time.RFC3339Nano)))
}
func viewerScopeSource(def *model.ListDef)string {
 return def.AppToken+"\x00"+def.TableID+"\x00"+def.ViewID
}

// InvalidateViewerScope removes one user's cached verification for a list.
// This must be called on user action and whenever the app controls permission changes.
// External Feishu grants can change asynchronously; strict real-time revocation requires
// revalidation on every request instead of accepting this TTL.
func (s *WorkbenchService) ViewerScopeMockMode() bool { return s.cfg.Snapshot().Server.Mock }

func (s *WorkbenchService) InvalidateViewerScope(openID,listID string) {
 s.viewerMu.Lock()
 defer s.viewerMu.Unlock()
 if s.viewerScopes==nil{return}
 for k:=range s.viewerScopes{
  if (openID==""||k.OpenID==openID)&&(listID==""||k.ListID==listID){delete(s.viewerScopes,k)}
 }
}

// ListDataForViewer is the only approved data-read path for non-system-admin users.
// When force is true, refresh this actor's view; NEVER refresh project-wide caches.
// On missing token, API error, or identity mismatch it fails closed.
func (s *WorkbenchService) ListDataForViewer(listID,openID string,systemAdmin,force bool)(*model.ListCache,error){
 // Even iBPC system administrators must use THEIR OWN Feishu user scope
 // for interactive data reads. Privileged shared cache is internal-sync only.
 _ = systemAdmin
 if openID=="" {return nil,ErrViewerAuthRequired}
 def:=s.store.GetListDef(listID)
 if def==nil{return nil,ErrListNotFound}
 if s.cfg.Snapshot().Server.Mock { cache,_,err:=s.ListData(listID);return cache,err } // Synthetic fixtures only, never live.
 // A personal token must exist. No fallback to tenant_access_token or seed admin.
 auth:=s.personalAuth(openID)
 if auth==nil || (auth.AccessToken==""&&auth.RefreshToken=="") || (auth.OpenID!=""&&auth.OpenID!=openID) {
   return nil,ErrViewerAuthRequired
 }
 source:=viewerScopeSource(def)
 authKey:=viewerScopeAuthFingerprint(auth)
 key:=viewerScopeKey{OpenID:openID,ListID:listID}
 if force{s.InvalidateViewerScope(openID,listID)}
 for {
   s.viewerMu.Lock()
   if entry,ok:=s.viewerScopes[key];ok{
      if time.Now().Before(entry.Until)&&entry.Source==source&&entry.Auth==authKey{
        cache:=cloneViewerScopeData(entry.Cache)
        s.viewerMu.Unlock()
        return cache,nil
      }
      delete(s.viewerScopes,key)
   }
   if active:=s.viewerLoads[key];active!=nil {
     s.viewerMu.Unlock()
     <-active.Done
     // After refresh or error, check cache again. Avoid unbounded retries:
     // on failure, next call will receive a new Feishu failure.
     continue
   }
   if s.viewerLoads==nil{s.viewerLoads=make(map[viewerScopeKey]*viewerScopeCall)}
   call:=&viewerScopeCall{Done:make(chan struct{})}
   s.viewerLoads[key]=call
   s.viewerMu.Unlock()

   var fields []model.ListField
   var records []model.ListRecord
   var fetchErr error
   s.WithActor(openID,func(){
     current:=s.client.GetUserAuth()
     if current==nil||current.OpenID!=openID {
       fetchErr=ErrViewerAuthRequired
       return
     }
     if current.AccessToken=="" && current.RefreshToken=="" {
       fetchErr=ErrViewerAuthRequired
       return
     }
     fields,records,fetchErr=s.bitableService.FetchGenericTable(def.AppToken,def.TableID,def.ViewID)
   })
   if fetchErr==nil && fields==nil {
     fetchErr=fmt.Errorf("%w: 飞书未返回字段定义",ErrViewerDataUnavailable)
   }
   fresh:=&model.ListCache{
     Fields:fields,Records:records,LastSyncedAt:time.Now(),
   }
   s.viewerMu.Lock()
   delete(s.viewerLoads,key)
   if fetchErr==nil{
     // Avoid accepting a snapshot if OAuth grants changed while fetching.
     after:=s.personalAuth(openID)
     if after==nil||after.OpenID!=openID {
       fetchErr=ErrViewerAuthRequired
     }else{
       // A refreshed token from this request is legitimate; retain newest identity stamp.
       latest:=viewerScopeAuthFingerprint(after)
       if s.viewerScopes==nil{s.viewerScopes=make(map[viewerScopeKey]viewerScopeEntry)}
       s.viewerScopes[key]=viewerScopeEntry{Source:source,Auth:latest,Until:time.Now().Add(viewerScopeTTL),Cache:cloneViewerScopeData(fresh)}
     }
   }
   close(call.Done)
   s.viewerMu.Unlock()
   if fetchErr!=nil{
     if errors.Is(fetchErr,ErrViewerAuthRequired)||errors.Is(fetchErr,feishu.ErrUserAuthRequired)||errors.Is(fetchErr,feishu.ErrUserAuthExpired){
       return nil,ErrViewerAuthRequired
     }
     return nil,fmt.Errorf("%w: %v",ErrViewerDataUnavailable,fetchErr)
   }
   return cloneViewerScopeData(fresh),nil
 }
}

// AllListItemsForViewer never exposes any records from the privileged shared cache.
// If one list cannot be authorized, fail the complete response rather than mix access scopes.
func (s *WorkbenchService) AllListItemsForViewer(openID string,systemAdmin bool)([]ListItem,error){
 if systemAdmin && s.cfg.Snapshot().Server.Mock{return s.AllListItems(),nil}
 out:=[]ListItem{}
 for _,def:=range s.store.ListListDefs(){
   c,err:=s.ListDataForViewer(def.ID,openID,false,false)
   if err!=nil{return nil,err}
   tf:=listTitleField(def,c.Fields)
   for i,r:=range c.Records {
     title:=r.Fields[tf]
     if title=="" {title=fmt.Sprintf("%s #%d",def.Name,i+1)}
     out=append(out,ListItem{ListID:def.ID,ListName:def.Name,RecordID:r.RecordID,Title:title,TitleField:tf,Seq:i+1})
   }
 }
 return out,nil
}

// VisibleListDefs limits returned field metadata to names returned by the same
// user-scoped API. If a table itself is inaccessible it is not listed.
func (s *WorkbenchService) VisibleListDefs(openID string,systemAdmin bool)([]*model.ListDef,error){
 if systemAdmin{return s.ListDefs(),nil}
 out:=[]*model.ListDef{}
 for _,d:=range s.store.ListListDefs(){
  if _,err:=s.ListDataForViewer(d.ID,openID,false,false);err!=nil{
    if errors.Is(err,ErrViewerAuthRequired){return nil,err}
    continue
  }
  // Do not disclose the manager's original link or source tokens.
  copy:=*d
  if !s.cfg.Snapshot().Server.Mock {copy.AppToken="";copy.TableID="";copy.ViewID="";copy.SourceURL=""}
  out=append(out,&copy)
 }
 return out,nil
}


// ViewerSourceSnapshotUnderActor must be called ONLY when the HTTP guard already
// holds the Feishu actorMu lock. It makes a fresh user-only request and never
// consults the shared privileged cache. Do not call ListDataForViewer here:
// that would attempt to acquire actorMu a second time and deadlock.
func (s *WorkbenchService) ViewerSourceSnapshotUnderActor(openID,listID string)(*model.ListCache,error){
 if s.cfg.Snapshot().Server.Mock { c,_,err:=s.ListData(listID);return c,err }
 def:=s.store.GetListDef(listID)
 if def==nil{return nil,ErrListNotFound}
 auth:=s.client.GetUserAuth()
 if auth==nil||auth.OpenID!=openID||(auth.AccessToken==""&&auth.RefreshToken==""){
  return nil,ErrViewerAuthRequired
 }
 fields,records,err:=s.bitableService.FetchGenericTable(def.AppToken,def.TableID,def.ViewID)
 if err!=nil{return nil,fmt.Errorf("%w: %v",ErrViewerDataUnavailable,err)}
 if fields==nil{return nil,ErrViewerDataUnavailable}
 return &model.ListCache{Fields:fields,Records:records,LastSyncedAt:time.Now()},nil
}

// VerifySourcesUnderActor ensures selected source records are actually included
// in the current caller's Feishu-visible record collection before disclosure
// through task dispatch, thread binding or read/write operations.
func (s *WorkbenchService) VerifySourcesUnderActor(openID string,items []model.SourceItem)error{
 if len(items)==0{return nil}
 snapshots:=map[string]*model.ListCache{}
 for _,item:=range model.NormalizeSourceItems(items){
  if snapshots[item.ListID]==nil {
   c,err:=s.ViewerSourceSnapshotUnderActor(openID,item.ListID)
   if err!=nil{return err}
   snapshots[item.ListID]=c
  }
  found:=false
  for _,rec:=range snapshots[item.ListID].Records{
   if rec.RecordID==item.RecordID{found=true;break}
  }
  if !found{return ErrViewerDataUnavailable}
 }
 return nil
}


// ScopedSourceItemsUnderActor returns only the selected records and fields actually
// present in the authenticated user's Feishu API response. Never include values
// from the shared administrator cache when creating a group topic.
func (s *WorkbenchService) ScopedSourceItemsUnderActor(openID string,raw []model.SourceItem)([]model.SourceItem,*model.Task,error){
 items:=model.NormalizeSourceItems(raw)
 if len(items)==0{return items,nil,nil}
 visible:=map[string]*model.ListCache{}
 var brief *model.Task
 for i:=range items {
  it:=&items[i]
  def:=s.store.GetListDef(it.ListID)
  if def==nil{return nil,nil,ErrListNotFound}
  c:=visible[it.ListID]
  if c==nil{
   var err error
   c,err=s.ViewerSourceSnapshotUnderActor(openID,it.ListID)
   if err!=nil{return nil,nil,err}
   visible[it.ListID]=c
  }
  var rec *model.ListRecord
  seq:=0
  for n:=range c.Records{if c.Records[n].RecordID==it.RecordID{rec=&c.Records[n];seq=n+1;break}}
  if rec==nil{return nil,nil,ErrViewerDataUnavailable}
  titleField:=listTitleField(def,c.Fields)
  it.Title=rec.Fields[titleField]
  if it.Title==""{it.Title=fmt.Sprintf("%s #%d",def.Name,seq)}
  if i==0{
   brief=&model.Task{
     ID:it.RecordID,BitableRecordID:it.RecordID,
     Code:fmt.Sprintf("%s #%d",def.Name,seq),
     Title:it.Title,
     Fields:map[string]interface{}{},
   }
   allowedFields:=map[string]bool{}
   for _,field:=range c.Fields{allowedFields[field.Name]=true}
   if allowedFields[def.AssigneeField]{brief.Assignee=rec.Fields[def.AssigneeField]}
   for key,val:=range rec.Fields {if allowedFields[key]{brief.Fields[key]=val}}
  }
 }
 return items,brief,nil
}

// Prevent a slow remote request for one user from preventing service writes for everyone.
var _ sync.Locker = (*sync.Mutex)(nil)
