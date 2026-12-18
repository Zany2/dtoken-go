package utils

import "strings"

// StorageVersionSegment identifies the storage layout. StorageVersionSegment 标识存储布局。
const StorageVersionSegment = "v1:"

// StorageNamespace encodes independent namespace components and appends the current storage version. StorageNamespace 编码独立命名空间组件并追加当前存储版本。
func StorageNamespace(prefix, authType string) string {
	encode := func(value string) string {
		value = strings.TrimSuffix(value, ":")
		value = strings.ReplaceAll(value, "\\", "\\\\")
		return strings.ReplaceAll(value, ":", "\\:") + ":"
	}
	return encode(prefix) + encode(authType) + StorageVersionSegment
}
