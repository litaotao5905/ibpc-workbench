package service

import "ibpc-workbench/model"

// 配置中心（问题49）的变更记录存全局账户库：系统 / 项目 / 个人配置的修改都记在同一处，便于统一查看与撤销。

// AppendConfigChange 记录一次配置变更
func (s *WorkbenchService) AppendConfigChange(c model.ConfigChange) error {
	return s.accountStore.AppendConfigChange(c)
}

// ListConfigChanges 配置变更记录（新的在前）
func (s *WorkbenchService) ListConfigChanges() []model.ConfigChange {
	return s.accountStore.ListConfigChanges()
}

// GetConfigChange 按 ID 取变更记录
func (s *WorkbenchService) GetConfigChange(id string) (model.ConfigChange, bool) {
	return s.accountStore.GetConfigChange(id)
}

// MarkConfigChangeReverted 标记已撤销
func (s *WorkbenchService) MarkConfigChangeReverted(id, revertID string) error {
	return s.accountStore.MarkConfigChangeReverted(id, revertID)
}
