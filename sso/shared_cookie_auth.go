package sso

import (
	"context"
	"errors"
	"fmt"
	"time"

	dtoken "github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
)

// authBackend borrows a fixed engine and binds its tokens to one deployment. authBackend 借用固定引擎，将令牌限定在一种部署方式中。
type authBackend struct {
	manager    *dtoken.Manager
	namespace  string
	maxAge     time.Duration
	deployment Deployment
	clientID   string // Set only on a read-only pattern-two application view. 仅模式二应用的只读视图设置该值。
}

// NewSharedCookieAuthOptions binds pattern one to a caller-owned Auth with automatic renewal disabled. NewSharedCookieAuthOptions 为模式一绑定调用方持有且关闭自动续期的专用 Auth。
func NewSharedCookieAuthOptions(auth *dtoken.Auth, cookie CookieOptions) (HTTPOptions, error) {
	return newAuthCenterOptions(auth, cookie, DeploymentSharedCookie)
}

// NewSharedStoreAuthOptions shares one engine login through local Ticket exchange in pattern two. NewSharedStoreAuthOptions 为模式二本地票据兑换配置共享引擎登录。
func NewSharedStoreAuthOptions(auth *dtoken.Auth, cookie CookieOptions) (HTTPOptions, error) {
	return newAuthCenterOptions(auth, cookie, DeploymentSharedStore)
}

// NewIndependentAuthOptions binds the pattern-three center to its own engine. NewIndependentAuthOptions 为模式三中心绑定独立认证引擎。
func NewIndependentAuthOptions(auth *dtoken.Auth, cookie CookieOptions) (HTTPOptions, error) {
	return newAuthCenterOptions(auth, cookie, DeploymentHTTP)
}

// newAuthCenterOptions keeps the center cookie within the fixed engine lifetime. newAuthCenterOptions 限制中心 Cookie 不超过引擎固定期限。
func newAuthCenterOptions(auth *dtoken.Auth, cookie CookieOptions, mode Deployment) (HTTPOptions, error) {
	backend, err := newAuthBackend(auth, cookie.MaxAge, mode)
	if err != nil {
		return HTTPOptions{}, err
	}
	cookie.MaxAge = backend.maxAge
	opts, err := newCenterOptions(backend.manager.GetStorage(), backend, cookie)
	if err == nil && mode == DeploymentHTTP {
		opts.LogoutCallbackMaxAttempts = 2
	}
	return opts, err
}

// newAuthBackend keeps engine ownership with the caller. newAuthBackend 保留调用方对引擎的所有权。
func newAuthBackend(auth *dtoken.Auth, maxAge time.Duration, mode Deployment) (*authBackend, error) {
	manager := auth.Manager()
	if manager == nil {
		return nil, configError("Sessions.Auth", "requires an open Auth", derror.ErrManagerNotFound)
	}
	cfg := manager.GetConfig()

	// A raw UUID has no embedded expiry. Sliding renewal would outlive the fixed browser grant. 原始 UUID 不携带期限，滑动续期会超出浏览器授权的固定期限。
	if cfg.AutoRenew {
		return nil, configError("Sessions.Auth.AutoRenew", "disable automatic renewal for browser tokens", nil)
	}
	if maxAge < 0 {
		return nil, configError("Cookie.MaxAge", "cannot be negative", nil)
	}
	if maxAge == 0 {
		maxAge = DefaultCookieOptions().MaxAge
	}
	if cfg.Timeout > 0 {
		maxAge = min(maxAge, time.Duration(cfg.Timeout)*time.Second)
	}
	return &authBackend{manager: manager, namespace: cfg.AuthType, maxAge: maxAge, deployment: mode}, nil
}

// Create publishes the browser UUID through the engine's normal login lifecycle. Create 通过引擎的标准登录流程登记浏览器 UUID。
func (b *authBackend) Create(ctx context.Context, request SessionCreate) (*SessionInfo, error) {
	if b.clientID != "" {
		return nil, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := newSharedBrowserSession(request, b.namespace, b.maxAge)
	if err != nil {
		return nil, err
	}
	if err := b.login(ctx, info); err != nil {
		return nil, err
	}
	return info, nil
}

// login registers an approved center or application UUID with its fixed deadline. login 按固定期限登记已获授权的中心或应用 UUID。
func (b *authBackend) login(ctx context.Context, info *SessionInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ttl := time.Until(info.ExpiresAt)
	if ttl <= 0 {
		return ErrRequestExpired
	}
	_, err := b.manager.LoginWithOptions(ctx, dtoken.ManagerLoginOptions{
		LoginID: info.LoginID, Token: info.Token, Timeout: ttl,
		Device: info.Device, DeviceID: info.DeviceID,
	})
	if err != nil {
		if errors.Is(err, derror.ErrAccountDisabled) || errors.Is(err, derror.ErrDeviceDisabled) || errors.Is(err, derror.ErrLoginLimitExceeded) {
			return fmt.Errorf("%w: %w", ErrAuthorizationDenied, err)
		}
		return err
	}
	return checkSessionWrite(ctx, b, info.Token, info.ExpiresAt)
}

// Resolve uses the primary login check and leaves storage failures visible. Resolve 复用核心登录校验并保留存储故障。
func (b *authBackend) Resolve(ctx context.Context, token string) (*SessionInfo, error) {
	id, err := b.resolveLoginID(ctx, token)
	if err != nil || id == "" {
		return nil, err
	}
	info := &SessionInfo{LoginID: id, Namespace: b.namespace, Token: token}
	if b.clientID != "" {
		info.Grant = &SessionGrant{ClientID: b.clientID, CenterID: id, CenterSessionID: sessionDigest(token)}
		return info, nil
	}
	info.CenterSessionID = sessionDigest(token)
	if b.deployment == DeploymentHTTP {
		// A reused login must still bound independent application grants. 复用中心登录时仍需限制独立应用的授权期限。
		info.ExpiresAt, err = b.tokenDeadline(ctx, token)
		if err != nil || info.ExpiresAt.IsZero() {
			return nil, err
		}
	}
	return info, nil
}

// tokenDeadline counts lookup time against the grant and preserves subsecond TTLs. tokenDeadline 将查询耗时计入授权期限，保留不足一秒的剩余时间。
func (b *authBackend) tokenDeadline(ctx context.Context, token string) (time.Time, error) {
	start := time.Now()
	ttl, err := b.manager.GetTokenTTLDuration(ctx, token)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	deadline := start.Add(min(ttl, b.maxAge))
	if !time.Now().Before(deadline) {
		return time.Time{}, ctx.Err()
	}
	return deadline, ctx.Err()
}

// resolveLoginID avoids building a session or hashing the UUID for identity-only requests. resolveLoginID 在仅查询身份时省去会话构建和 UUID 摘要计算。
func (b *authBackend) resolveLoginID(ctx context.Context, token string) (string, error) {
	if err := ctx.Err(); err != nil || !validSharedToken(token) {
		return "", err
	}
	id, err := b.manager.GetLoginID(ctx, token)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		if errors.Is(err, derror.ErrInvalidToken) || errors.Is(err, derror.ErrTokenExpired) ||
			errors.Is(err, derror.ErrTokenKickout) || errors.Is(err, derror.ErrTokenReplaced) || errors.Is(err, derror.ErrActiveTimeout) {
			return "", nil
		}
		return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return id, nil
}

// Revoke removes one terminal or a pattern-three center account through the engine. Revoke 通过引擎注销单个终端或模式三中心账号。
func (b *authBackend) Revoke(ctx context.Context, request SessionRevoke) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.clientID != "" {
		return ErrLogoutScopeUnsupported
	}
	if b.deployment == DeploymentHTTP && request.Scope == RevokeSessionAccount {
		if request.LoginID == "" || request.Token != "" {
			return ErrInvalidRequest
		}
		if err := b.manager.LogoutByLoginID(ctx, request.LoginID); err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		return ctx.Err()
	}
	if request.Scope != RevokeSessionToken {
		return ErrLogoutScopeUnsupported
	}
	if request.LoginID != "" || !validSharedToken(request.Token) {
		return ErrInvalidRequest
	}
	if err := b.manager.Logout(ctx, request.Token); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return ctx.Err()
}

// resolveCenter checks a non-bearer link against the account's existing terminals. resolveCenter 利用账号已有终端核对非登录凭据的关联标识。
func (b *authBackend) resolveCenter(ctx context.Context, loginID, link string) (*SessionInfo, error) {
	if !validSharedDigest(link) {
		return nil, nil
	}
	tokens, err := b.manager.GetTokenValueListByLoginID(ctx, loginID)
	if err != nil {
		return nil, err
	}
	for _, token := range tokens {
		if sessionDigest(token) != link {
			continue
		}
		id, err := b.resolveLoginID(ctx, token)
		if err != nil || id == "" {
			return nil, err
		}
		info := &SessionInfo{LoginID: id, CenterSessionID: link}
		if b.deployment == DeploymentHTTP {
			info.ExpiresAt, err = b.tokenDeadline(ctx, token)
			if err != nil || info.ExpiresAt.IsZero() {
				return nil, err
			}
		}
		return info, nil
	}
	return nil, ctx.Err()
}
