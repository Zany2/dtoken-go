package gf

import (
	"context"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	requestcontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/gogf/gf/v2/net/ghttp"
)

// identityKey isolates verified identities from application context keys. identityKey 将已验证身份与业务上下文键隔离。
type identityKey struct{}

// requestIdentity binds the verified pair to the original request scope and credential. requestIdentity 将已验证的身份信息绑定到原请求作用域和凭证。
type requestIdentity struct {
	loginID  string
	authType string
	scope    *requestcontext.DTokenContext
	token    string
}

// checkRequestAccess publishes the identity only after every required check succeeds. checkRequestAccess 仅在全部鉴权条件通过后写入请求身份。
func checkRequestAccess(r *ghttp.Request, scope *requestcontext.DTokenContext, req authcheck.Request, opts authcheck.AccessOptions) error {
	req.TokenValue = scope.GetTokenValue()
	mgr := scope.GetManager()
	loginID, err := authcheck.CheckAndGetLoginID(r.Context(), mgr, req, opts)
	if err != nil {
		return err
	}

	if loginID != "" {
		r.SetCtxVar(identityKey{}, &requestIdentity{
			loginID:  loginID,
			authType: manager.RuntimeConfig(mgr).AuthType,
			scope:    scope,
			token:    req.TokenValue,
		})
	}
	return nil
}

// GetCurrentIdentityByCtx returns the middleware-verified account and normalized auth type without reading storage. GetCurrentIdentityByCtx 一次读取中间件已验证的账号 ID 和规范化认证体系，不访问存储。
func GetCurrentIdentityByCtx(ctx context.Context) (loginID, authType string, err error) {
	if ctx == nil {
		return "", "", derror.ErrNotLogin
	}
	identity, _ := ctx.Value(identityKey{}).(*requestIdentity)
	if identity == nil {
		return "", "", derror.ErrNotLogin
	}

	// An older context must not outlive a later check or a switch to another manager. 后续重新鉴权或切换 Manager 后，旧上下文不能继续提供身份。
	r := ghttp.RequestFromCtx(ctx)
	if r == nil || r.IsExited() || identity.scope.GetRequestContext().IsAborted() {
		return "", "", derror.ErrNotLogin
	}
	active := r.Context()
	if active.Value(identityKey{}) != identity || active.Value(DTokenCtxKey) != identity.scope {
		return "", "", derror.ErrNotLogin
	}
	if identity.scope.GetManager().IsClosed() {
		return "", "", derror.ErrManagerNotFound
	}
	if identity.scope.GetTokenValue() != identity.token {
		return "", "", derror.ErrNotLogin
	}
	return identity.loginID, identity.authType, nil
}

// GetCurrentLoginIDByCtx reads the account ID verified by GoFrame middleware without consulting storage. GetCurrentLoginIDByCtx 读取 GoFrame 中间件已验证的账号 ID，不访问存储。
func GetCurrentLoginIDByCtx(ctx context.Context) (string, error) {
	id, _, err := GetCurrentIdentityByCtx(ctx)
	return id, err
}

// GetCurrentAuthTypeByCtx reads the verified manager's normalized auth type without consulting storage. GetCurrentAuthTypeByCtx 读取已验证身份所属的规范化认证体系，不访问存储。
func GetCurrentAuthTypeByCtx(ctx context.Context) (string, error) {
	_, authType, err := GetCurrentIdentityByCtx(ctx)
	return authType, err
}
