package service

import (
	"context"
	"sort"
	"strings"
	"time"
)

const maxPersonalMemoryTTLSeconds = 365 * 24 * 60 * 60

func (s *MemoryService) SavePersonal(ctx context.Context, who Actor, id string, in PersonalMemoryInput) (PersonalMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return PersonalMemory{}, err
	}
	if _, err := s.authorizedGateway(); err != nil {
		return PersonalMemory{}, err
	}
	switch in.Kind {
	case MemoryTerminology, MemoryCommonField, MemoryDraft:
	default:
		return PersonalMemory{}, ErrMemoryInvalid
	}
	if in.TTLSeconds < 0 || in.TTLSeconds > maxPersonalMemoryTTLSeconds ||
		(id != "" && (!safeMemoryID(id) || in.Version == 0)) || (id == "" && in.Version != 0) {
		return PersonalMemory{}, ErrMemoryInvalid
	}
	item := PersonalMemory{ID: id, Kind: in.Kind, Text: strings.TrimSpace(in.Text), Disabled: in.Disabled, UpdatedAt: s.now()}
	if !s.contentSafe(ctx, who, item.Text) {
		return PersonalMemory{}, ErrMemorySensitive
	}
	if in.TTLSeconds > 0 {
		expires := item.UpdatedAt.Add(time.Duration(in.TTLSeconds) * time.Second)
		item.ExpiresAt = &expires
	}
	creating := id == ""
	if creating {
		var err error
		item.ID, err = newMemoryID()
		if err != nil {
			return PersonalMemory{}, err
		}
	}
	err := s.update(ctx, who, MemoryManageFeature, false, func(data *memoryDiskState) error {
		items := data.Personal[who.OpenID]
		if items == nil {
			items = make(map[string]PersonalMemory)
			data.Personal[who.OpenID] = items
		}
		prev, exists := items[item.ID]
		now := s.now()
		if !creating && (!exists || personalExpired(prev, now)) {
			return ErrMemoryMissing
		}
		if (creating && exists) || (!creating && prev.Version != in.Version) {
			return ErrMemoryConflict
		}
		total := 0
		for _, owned := range data.Personal {
			for id, item := range owned {
				if personalExpired(item, now) {
					delete(owned, id)
				}
			}
			total += len(owned)
		}
		if creating && total >= memoryMaxItems {
			return ErrMemoryCapacity
		}
		item.Version = prev.Version + 1
		items[item.ID] = item
		return nil
	})
	if err != nil {
		return PersonalMemory{}, err
	}
	return item, nil
}

func personalExpired(item PersonalMemory, now time.Time) bool {
	return item.ExpiresAt != nil && !now.Before(*item.ExpiresAt)
}

func (s *MemoryService) PersonalItems(ctx context.Context, who Actor) ([]PersonalMemory, error) {
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return nil, err
	}
	if _, err := s.authorizedGateway(); err != nil {
		return nil, err
	}
	data, err := s.read()
	if err != nil {
		return nil, err
	}
	items := make([]PersonalMemory, 0)
	for _, item := range data.Personal[who.OpenID] {
		if !personalExpired(item, s.now()) && s.contentSafe(ctx, who, item.Text) {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	data, err = s.read()
	if err != nil {
		return nil, err
	}
	out := items[:0]
	for _, item := range items {
		if data.Personal[who.OpenID][item.ID].Version == item.Version && !personalExpired(item, s.now()) {
			out = append(out, item)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.authorize(who, MemoryManageFeature, false); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *MemoryService) DeletePersonal(ctx context.Context, who Actor, id string, version uint64) error {
	if !safeMemoryID(id) || version == 0 {
		return ErrMemoryInvalid
	}
	return s.update(ctx, who, MemoryManageFeature, false, func(data *memoryDiskState) error {
		items := data.Personal[who.OpenID]
		prev, exists := items[id]
		if !exists {
			return ErrMemoryMissing
		}
		if prev.Version != version {
			return ErrMemoryConflict
		}
		delete(items, id)
		if len(items) == 0 {
			delete(data.Personal, who.OpenID)
		}
		return nil
	})
}
