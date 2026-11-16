package service

import (
 "errors"
 "fmt"
 "strings"
 "sync"
 "time"

 "ibpc-workbench/feishu"
 "ibpc-workbench/model"
)

var (
 ErrNotChatMember=errors.New("当前账号不在项目飞书群，不能查看会话")
 ErrChatMembershipUnverified=errors.New("无法验证当前账号的飞书群成员身份，请检查网络或稍后重试")
 ErrChatMembershipNeedsAuth=errors.New("当前登录人的飞书个人授权尚未完成或已过期")
 ErrChatMembershipAppScope=errors.New("应用缺少查询飞书群成员身份的权限，请管理员检查开放平台应用权限")
)
const chatMemberTTL=2*time.Minute

type chatMemberKey struct{OpenID,ChatID string}
type chatMemberEntry struct{Member bool;Until time.Time;Auth [32]byte}
type chatMemberCall struct{Done chan struct{};Err error}
type chatMemberState struct{
 sync.Mutex
 entries map[chatMemberKey]chatMemberEntry
 calls map[chatMemberKey]*chatMemberCall
}

// ProjectChatID resolves the configured chat for this project.
func (s *WorkbenchService) ProjectChatID()string{
 return strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupChatID)
}

// RequireChatMember always verifies with the actual user's Feishu token, not
// with the bot's credentials. Positive and negative results are user-scoped.
// On uncertainty it fails closed, but does NOT hold the shared Feishu actor
// lock when a usable, user-bound access token has already been persisted.
func (s *WorkbenchService) RequireChatMember(openID,chatID string)error{
 if s.cfg.Snapshot().Server.Mock{return nil}
 if openID==""||chatID==""{return ErrChatMembershipUnverified}
 auth:=s.personalAuth(openID)
 if auth==nil||(auth.AccessToken==""&&auth.RefreshToken==""){return ErrChatMembershipNeedsAuth}
 if auth.OpenID!=""&&auth.OpenID!=openID{return ErrChatMembershipNeedsAuth}
 key:=chatMemberKey{OpenID:openID,ChatID:chatID}
 stamp:=viewerScopeAuthFingerprint(auth)
 for {
  now:=time.Now()
  s.chatMembers.Lock()
  if entry,ok:=s.chatMembers.entries[key];ok && entry.Auth==stamp && now.Before(entry.Until) {
   s.chatMembers.Unlock()
   if entry.Member{return nil}
   return ErrNotChatMember
  }
  if inFlight:=s.chatMembers.calls[key];inFlight!=nil{
   s.chatMembers.Unlock()
   <-inFlight.Done
   if inFlight.Err!=nil{return inFlight.Err}
   // The preceding request completed; re-read its cached authorization.
   continue
  }
  if s.chatMembers.calls==nil{s.chatMembers.calls=make(map[chatMemberKey]*chatMemberCall)}
  call:=&chatMemberCall{Done:make(chan struct{})}
  s.chatMembers.calls[key]=call
  s.chatMembers.Unlock()

  member,err:=s.checkChatMemberForAuth(openID,chatID,auth)
  current:=s.personalAuth(openID)
  if err==nil && (current==nil || viewerScopeAuthFingerprint(current)!=stamp) {
   err=ErrChatMembershipNeedsAuth
  }
  mapped:=chatMemberCheckError(err)
  if mapped==nil&&!member{mapped=ErrNotChatMember}

  s.chatMembers.Lock()
  // Do not cache any response under a different authorization identity.
  if err==nil {
   if s.chatMembers.entries==nil{s.chatMembers.entries=map[chatMemberKey]chatMemberEntry{}}
   s.chatMembers.entries[key]=chatMemberEntry{
    Member:member,Until:time.Now().Add(chatMemberTTL),Auth:stamp,
   }
  } else {
   delete(s.chatMembers.entries,key)
  }
  call.Err=mapped
  delete(s.chatMembers.calls,key)
  close(call.Done)
  s.chatMembers.Unlock()
  return mapped
 }
}

func (s *WorkbenchService) checkChatMemberForAuth(openID,chatID string,auth *model.FeishuUserAuth)(bool,error){
 if s.imService==nil{return false,ErrChatMembershipUnverified}
 // Valid access tokens can be used concurrently without mutating the global
 // Feishu client identity. Background Bitable sync no longer delays chat access.
 if auth.OpenID==openID && auth.AccessToken!="" &&
    (auth.ExpiresAt.IsZero()||time.Until(auth.ExpiresAt)>time.Minute) {
  member,err:=s.imService.IsInChatWithToken(chatID,auth.AccessToken)
  if err==nil || !(feishu.IsUserTokenInvalidError(err)||errors.Is(err,feishu.ErrUserAuthExpired)){return member,err}
  // A token may have been revoked before its recorded expiry: refresh once.
 }
 var member bool
 var err error
 s.WithActor(openID,func(){
  current:=s.client.GetUserAuth()
  if current==nil||(current.OpenID!=openID&&!(current.OpenID==""&&openID==model.SeedAdminOpenID)){
   err=ErrChatMembershipNeedsAuth;return
  }
  member,err=s.imService.IsInChat(chatID)
 })
 return member,err
}

func chatMemberCheckError(err error)error{
 if err==nil{return nil}
 if errors.Is(err,ErrChatMembershipNeedsAuth)||errors.Is(err,feishu.ErrUserAuthRequired)||errors.Is(err,feishu.ErrUserAuthExpired){
  return ErrChatMembershipNeedsAuth
 }
 // Fly the distinct "application missing scope" error instead of claiming
 // "not a group member". Both are denied, but require different remediation.
 if feishu.IsPermissionError(err)||strings.Contains(err.Error(),"99991672")||
    strings.Contains(err.Error(),"99991679")||strings.Contains(err.Error(),"99991676"){
  return ErrChatMembershipAppScope
 }
 return ErrChatMembershipUnverified
}
