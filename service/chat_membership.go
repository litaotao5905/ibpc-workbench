package service

import (
 "errors"
 "fmt"
 "strings"
 "sync"
 "time"

 "ibpc-workbench/model"
)

var ErrNotChatMember=errors.New("当前账号不在项目飞书群，不能查看会话")
var ErrChatMembershipUnverified=errors.New("无法验证当前账号的飞书群成员身份，请检查个人授权或稍后重试")
const chatMemberTTL=2*time.Minute

type chatMemberKey struct{OpenID,ChatID string}
type chatMemberEntry struct{Member bool;Until time.Time;Auth [32]byte}
type chatMemberState struct{
 sync.Mutex
 entries map[chatMemberKey]chatMemberEntry
}

// ProjectChatID resolves the configured chat for this project.
func (s *WorkbenchService) ProjectChatID()string {
 return strings.TrimSpace(s.cfg.Snapshot().Feishu.GroupChatID)
}

// RequireChatMember validates the CURRENT user's membership in the Feishu group.
// It is intentionally fail-closed: no owner/seed-admin fallback, no stale
// membership allow on errors. Check before serving cached messages and media.
func (s *WorkbenchService) RequireChatMember(openID,chatID string)error{
 if s.cfg.Snapshot().Server.Mock{return nil}
 if openID==""||chatID==""{return ErrChatMembershipUnverified}
 auth:=s.personalAuth(openID)
 if auth==nil||(auth.AccessToken==""&&auth.RefreshToken==""){return ErrChatMembershipUnverified}
 key:=chatMemberKey{OpenID:openID,ChatID:chatID}
 stamp:=viewerScopeAuthFingerprint(auth)
 now:=time.Now()
 s.chatMembers.Lock()
 if e,ok:=s.chatMembers.entries[key];ok&&e.Auth==stamp&&now.Before(e.Until){
  s.chatMembers.Unlock()
  if e.Member{return nil}
  return ErrNotChatMember
 }
 s.chatMembers.Unlock()
 var member bool
 var err error
 s.WithActor(openID,func(){
  current:=s.client.GetUserAuth()
  if current==nil||(current.OpenID!=openID && !(current.OpenID==""&&openID==model.SeedAdminOpenID)){
    err=ErrChatMembershipUnverified;return
  }
  if s.imService==nil{err=ErrChatMembershipUnverified;return}
  member,err=s.imService.IsInChat(chatID)
 })
 if err!=nil{return fmt.Errorf("%w",ErrChatMembershipUnverified)}
 s.chatMembers.Lock()
 if s.chatMembers.entries==nil{s.chatMembers.entries=map[chatMemberKey]chatMemberEntry{}}
 s.chatMembers.entries[key]=chatMemberEntry{Member:member,Until:time.Now().Add(chatMemberTTL),Auth:stamp}
 s.chatMembers.Unlock()
 if !member{return ErrNotChatMember}
 return nil
}
