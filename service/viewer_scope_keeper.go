package service

import (
 "context"
 "sort"
 "time"
)

// StartViewerScopeKeeper refreshes active user-verified snapshots without
// waiting for a page request. Only already-authorized, already-used scopes
// are scheduled; first use always requires a synchronous identity check.
func (s *WorkbenchService) StartViewerScopeKeeper(ctx context.Context) {
 go func(){
   timer:=time.NewTicker(30*time.Second)
   defer timer.Stop()
   for {
     select {
     case <-ctx.Done():return
     case <-timer.C:
       budget:=4 // limit background calls per tick across ALL projects
       budget-=s.refreshViewerScopesDue(budget)
       s.projectMu.Lock()
       children:=make([]*WorkbenchService,0,len(s.projectServices))
       for _,child:=range s.projectServices{children=append(children,child)}
       s.projectMu.Unlock()
       for _,child:=range children{
         if budget<=0{break}
         budget-=child.refreshViewerScopesDue(budget)
       }
     }
   }
 }()
}

func (s *WorkbenchService) refreshViewerScopesDue(limit int)int {
 if limit<=0||s.cfg.Snapshot().Server.Mock{return 0}
 type due struct{key viewerScopeKey;verified time.Time}
 now:=time.Now()
 s.viewerMu.Lock()
 pending:=make([]due,0)
 for k,e:=range s.viewerScopes {
  if e.Cache!=nil && !now.Before(e.Until) && !now.Before(e.NextAttempt) && s.viewerLoads[k]==nil{
   pending=append(pending,due{k,e.Cache.LastSyncedAt})
  }
 }
 s.viewerMu.Unlock()
 // Give >30-minute stale scopes priority over less urgent 2-minute refreshes.
 sort.Slice(pending,func(i,j int)bool{return pending[i].verified.Before(pending[j].verified)})
 started:=0
 for _,p:=range pending{
  if started>=limit{break}
  def:=s.store.GetListDef(p.key.ListID)
  auth:=s.personalAuth(p.key.OpenID)
  s.viewerMu.Lock()
  e,exists:=s.viewerScopes[p.key]
  if !exists||e.Cache==nil||s.viewerLoads[p.key]!=nil||now.Before(e.Until)||now.Before(e.NextAttempt){
   s.viewerMu.Unlock();continue
  }
  // Scope source changed, auth was removed, or identity was re-authorized.
  if def==nil||auth==nil||(auth.AccessToken==""&&auth.RefreshToken=="")||
    e.Source!=viewerScopeSource(def)||e.Auth!=viewerScopeAuthFingerprint(auth){
   delete(s.viewerScopes,p.key)
   if s.viewerScopeEpoch==nil{s.viewerScopeEpoch=map[viewerScopeKey]uint64{}}
   s.viewerScopeEpoch[p.key]++
   s.viewerMu.Unlock()
   continue
  }
  if s.viewerLoads==nil{s.viewerLoads=map[viewerScopeKey]*viewerScopeCall{}}
  call:=&viewerScopeCall{Done:make(chan struct{}),FirstPage:make(chan struct{})}
  s.viewerLoads[p.key]=call
  epoch:=s.viewerScopeEpoch[p.key]
  s.viewerMu.Unlock()
  go s.fetchAndStoreViewerScope(p.key,e.Source,e.Auth,epoch,false,call)
  started++
 }
 return started
}
