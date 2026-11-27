package storage

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"time"

	"ibpc-workbench/model"
)

const maxLocalBridgeDevices = 16

func (s *Store) AddLocalBridgeDevice(owner string, device model.LocalBridgeDevice) ([]model.LocalBridgeDevice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.LocalBridgeDevices == nil {
		s.data.LocalBridgeDevices = make(map[string][]model.LocalBridgeDevice)
	}
	old := s.data.LocalBridgeDevices[owner]
	next := append(append([]model.LocalBridgeDevice(nil), old...), device)
	var evicted []model.LocalBridgeDevice
	if len(next) > maxLocalBridgeDevices {
		cut := len(next) - maxLocalBridgeDevices
		evicted, next = next[:cut], next[cut:]
	}
	s.data.LocalBridgeDevices[owner] = next
	if err := s.save(); err != nil {
		s.data.LocalBridgeDevices[owner] = old
		return nil, err
	}
	return evicted, nil
}

func (s *Store) AuthenticateLocalBridge(id, token string) (string, model.LocalBridgeDevice) {
	hash := sha256.Sum256([]byte(token))
	s.mu.RLock()
	defer s.mu.RUnlock()
	for owner, devices := range s.data.LocalBridgeDevices {
		for _, device := range devices {
			if device.ID != id {
				continue
			}
			expected, err := hex.DecodeString(device.SecretHash)
			if err == nil && subtle.ConstantTimeCompare(hash[:], expected) == 1 {
				return owner, device
			}
		}
	}
	return "", model.LocalBridgeDevice{}
}

func (s *Store) TouchLocalBridge(owner, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	devices := s.data.LocalBridgeDevices[owner]
	for i := range devices {
		if devices[i].ID != id || !at.After(devices[i].LastSeenAt) {
			continue
		}
		old := devices[i].LastSeenAt
		devices[i].LastSeenAt = at
		if err := s.save(); err != nil {
			devices[i].LastSeenAt = old
			return err
		}
		break
	}
	return nil
}
