package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"ibpc-workbench/knowledge"
	"ibpc-workbench/storage"
)

type workbenchMemoryState struct {
	mu      sync.Mutex
	gateway func(*WorkbenchService) knowledge.Searcher
	screen  MemoryContentScreen
}

type MemoryService struct {
	projectID   string
	file        storage.MemoryFile
	state       *workbenchMemoryState
	gateway     func() knowledge.Searcher
	screen      MemoryContentScreen
	projectGate func(openID string, feature MemoryFeature, manage bool) bool
	now         func() time.Time
}

type memoryDiskState struct {
	Project  map[string]ProjectMemory             `json:"project"`
	Personal map[string]map[string]PersonalMemory `json:"personal"`
	Policy   map[string]PersonalMemoryPolicy      `json:"policy,omitempty"`
	Audit    MemoryAudit                          `json:"audit"`
}

func (s *WorkbenchService) memoryRoot() *WorkbenchService {
	if s.rootService != nil {
		return s.rootService
	}
	return s
}

// ConfigureMemory attaches A's authorization gateway and the content classifier
// at application composition time. The searcher must already route project IDs.
func (s *WorkbenchService) ConfigureMemory(gateway knowledge.Searcher, screen MemoryContentScreen) {
	s.configureMemory(func(*WorkbenchService) knowledge.Searcher { return gateway }, screen)
}

// ConfigureProjectMemory builds and reuses one A searcher for each project
// service. Call this during application startup, before handling requests.
func (s *WorkbenchService) ConfigureProjectMemory(factory func(*WorkbenchService) knowledge.Searcher, screen MemoryContentScreen) {
	if factory == nil {
		s.configureMemory(nil, screen)
		return
	}
	var projectSearchers sync.Map
	s.configureMemory(func(project *WorkbenchService) knowledge.Searcher {
		build, _ := projectSearchers.LoadOrStore(project, sync.OnceValue(func() knowledge.Searcher {
			return factory(project)
		}))
		return build.(func() knowledge.Searcher)()
	}, screen)
}

func (s *WorkbenchService) configureMemory(gateway func(*WorkbenchService) knowledge.Searcher, screen MemoryContentScreen) {
	state := &s.memoryRoot().memoryState
	state.mu.Lock()
	defer state.mu.Unlock()
	state.gateway, state.screen = gateway, screen
}

func (s *WorkbenchService) Memory() *MemoryService {
	root := s.memoryRoot()
	projectID := s.projectID
	if projectID == "" {
		projectID = "default"
	}
	state := &root.memoryState
	state.mu.Lock()
	gateway, screen := state.gateway, state.screen
	state.mu.Unlock()
	return &MemoryService{
		projectID: projectID,
		file:      storage.MemoryFile{DataDir: root.cfg.Snapshot().Server.DataDir, Project: projectID},
		state:     state, screen: screen,
		gateway: func() knowledge.Searcher {
			if gateway == nil {
				return nil
			}
			return gateway(s)
		},
		now: func() time.Time { return time.Now().UTC() },
		projectGate: func(openID string, feature MemoryFeature, manage bool) bool {
			return memoryProjectGate(s.GetProject(projectID), s.accountStore.UserByOpenID(openID), feature, manage)
		},
	}
}

func (s *MemoryService) authorizedGateway() (knowledge.Searcher, error) {
	if s.screen != nil {
		if gateway := s.gateway(); gateway != nil {
			return gateway, nil
		}
	}
	return nil, ErrMemoryUnavailable
}

func newMemoryID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func (s *MemoryService) read() (memoryDiskState, error) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	var data memoryDiskState
	err := s.file.Load(&data)
	return data, err
}

func (s *MemoryService) update(ctx context.Context, who Actor, feature MemoryFeature, manage bool, action func(*memoryDiskState) error) error {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.authorize(who, feature, manage); err != nil {
		return err
	}
	var data memoryDiskState
	if err := s.file.Load(&data); err != nil {
		return err
	}
	if data.Project == nil {
		data.Project = make(map[string]ProjectMemory)
	}
	if data.Personal == nil {
		data.Personal = make(map[string]map[string]PersonalMemory)
	}
	if err := action(&data); err != nil {
		return err
	}
	return s.file.Save(data)
}

func (s *MemoryService) audit(data *memoryDiskState, who Actor, feature MemoryFeature, event MemoryAuditEvent) {
	event.Time, event.ActorID, event.Feature = s.now(), who.OpenID, feature
	data.Audit.Events = append(data.Audit.Events, event)
	if len(data.Audit.Events) > memoryAuditLimit {
		data.Audit.Events = data.Audit.Events[len(data.Audit.Events)-memoryAuditLimit:]
	}
	if event.Usage != nil {
		if data.Audit.Tokens == nil {
			data.Audit.Tokens = make(map[MemoryFeature]MemoryTokenUsage)
		}
		sum := data.Audit.Tokens[feature]
		sum.InputTokens += event.Usage.InputTokens
		sum.OutputTokens += event.Usage.OutputTokens
		data.Audit.Tokens[feature] = sum
	}
}

func (s *MemoryService) Audit(who Actor) (MemoryAudit, error) {
	if err := s.authorize(who, MemoryManageFeature, true); err != nil {
		return MemoryAudit{}, err
	}
	data, err := s.read()
	if err != nil {
		return MemoryAudit{}, err
	}
	if err := s.authorize(who, MemoryManageFeature, true); err != nil {
		return MemoryAudit{}, err
	}
	return data.Audit, nil
}

// RecordUsage is an internal hook for measured usage from the calling platform.
// Actor IDs, audit records and token amounts have no public write endpoint.
func (s *MemoryService) RecordUsage(ctx context.Context, who Actor, feature MemoryFeature, usage MemoryTokenUsage) error {
	if !memoryReuseFeature(feature) || usage.InputTokens > 1_000_000_000 || usage.OutputTokens > 1_000_000_000 {
		return ErrMemoryInvalid
	}
	return s.update(ctx, who, feature, false, func(data *memoryDiskState) error {
		s.audit(data, who, feature, MemoryAuditEvent{Action: "measured_token_usage", Usage: &usage})
		return nil
	})
}
