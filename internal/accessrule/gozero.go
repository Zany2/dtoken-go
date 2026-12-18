package accessrule

import (
	"fmt"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
)

// GoZeroRoutes detects duplicate go-zero templates during generation and registration. GoZeroRoutes 在生成和注册阶段检查 go-zero 路由模板冲突。
type GoZeroRoutes map[string]string

// Add records a cleaned path, ignoring parameter names only for conflict detection. Add 记录清理后的路径，仅在检查冲突时忽略参数名。
func (routes GoZeroRoutes) Add(method, pattern string) error {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		return fmt.Errorf("%w: invalid go-zero method %q", derror.ErrInvalidParam, method)
	}
	if !strings.HasPrefix(pattern, "/") {
		return fmt.Errorf("%w: invalid go-zero path %q", derror.ErrInvalidParam, pattern)
	}

	// The native router treats any segment starting with a colon as a parameter. 原生路由将冒号开头的路径段视为参数。
	shape := pattern
	if strings.Contains(pattern, "/:") {
		segments := strings.Split(pattern, "/")
		for i, segment := range segments {
			if strings.HasPrefix(segment, ":") {
				segments[i] = ":"
			}
		}
		shape = strings.Join(segments, "/")
	}
	key := method + " " + shape
	if previous, ok := routes[key]; ok {
		return fmt.Errorf("%w: conflicting routes %s %s and %s %s", derror.ErrInvalidParam, method, previous, method, pattern)
	}
	routes[key] = pattern
	return nil
}
