//go:build !darwin && !linux

package catalog

// availableMemory reports zero on platforms with no cheap physical-memory
// query. The allocation policy treats unknown memory as the upper tier, so the
// omission degrades to a usable default rather than starving the model.
func availableMemory() uint64 { return 0 }
