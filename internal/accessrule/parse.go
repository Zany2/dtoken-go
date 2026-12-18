// Package accessrule parses static HTTP access metadata. accessrule 包解析静态 HTTP 鉴权元数据。
package accessrule

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
)

// Rule holds credential-independent checks for a route. Rule 保存与请求凭证无关的路由检查。
type Rule struct {
	// AuthType selects an optional namespace. AuthType 指定可选认证体系。
	AuthType string
	// Request contains login, restriction and grant requirements. Request 保存登录、封禁与授权条件。
	Request authcheck.Request
	// Access specifies service checks and independent grant logic. Access 指定服务检查与独立授权逻辑。
	Access authcheck.AccessOptions
}

// Parse infers login from any required grant or restriction check. Parse 在要求角色、权限或封禁检查时隐式启用登录校验。
func Parse(tags map[string]string, source string) (Rule, error) {
	var rule Rule
	var err error
	for _, key := range []string{"auth", "disable"} {
		if value, ok := tags[key]; ok && value != "true" && value != "false" {
			err = fmt.Errorf("%w: %s %s must be true or false", derror.ErrInvalidParam, source, key)
			return rule, err
		}
	}
	if name, ok := tags["authType"]; ok {
		rule.AuthType = strings.TrimSpace(name)
		if strings.Trim(rule.AuthType, ":") == "" {
			err = fmt.Errorf("%w: empty %s authType", derror.ErrInvalidParam, source)
			return rule, err
		}
	}

	if name, ok := tags["service"]; ok {
		rule.Access.Service = strings.TrimSpace(name)
		if rule.Access.Service == "" || strings.ContainsAny(rule.Access.Service, "&|(),") {
			err = fmt.Errorf("%w: %s service requires one name", derror.ErrInvalidParam, source)
			return rule, err
		}
	}
	if value, ok := tags["level"]; ok {
		level, err := strconv.Atoi(strings.TrimSpace(value))
		if rule.Access.Service == "" || err != nil || level < 0 {
			err = fmt.Errorf("%w: %s level requires service and a non-negative integer", derror.ErrInvalidParam, source)
			return rule, err
		}
		rule.Access.Level = level
	}

	req := &rule.Request
	req.Permissions, rule.Access.PermissionLogic, err = parseList(tags, source, "permission")
	if err != nil {
		return rule, err
	}
	req.Roles, rule.Access.RoleLogic, err = parseList(tags, source, "role")
	if err != nil {
		return rule, err
	}
	req.CheckDisable = tags["disable"] == "true"
	req.CheckLogin = tags["auth"] == "true" || rule.Access.Service != "" || authcheck.NeedAuth(*req)
	if req.CheckLogin && tags["auth"] == "false" {
		err = fmt.Errorf("%w: %s auth=false conflicts with access requirements", derror.ErrInvalidParam, source)
	}
	return rule, err
}

// parseList accepts one operator per group and rejects empty operands. parseList 每组只允许一种运算符，拒绝空操作数。
func parseList(tags map[string]string, source, key string) ([]string, authcheck.LogicType, error) {
	value, ok := tags[key]
	if !ok {
		return nil, "", nil
	}
	separator, logic := "&", authcheck.LogicAnd
	if strings.Contains(value, "|") {
		separator, logic = "|", authcheck.LogicOr
	}
	var values []string
	for part := range strings.SplitSeq(value, separator) {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, "&|(),") {
			return nil, "", fmt.Errorf("%w: invalid %s %s expression", derror.ErrInvalidParam, source, key)
		}
		if !slices.Contains(values, part) {
			values = append(values, part)
		}
	}
	return values, logic, nil
}
