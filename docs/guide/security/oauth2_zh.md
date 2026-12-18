[English](../security/oauth2.md) | 中文文档

# OAuth2 指南

## 概览

当前项目内置了一个轻量级 OAuth2 服务端实现，核心代码位于：

- `oauth2`
- `oauth2.Service`

服务接口和共享数据类型定义在 contract/oauth2，实现位于 oauth2，均随根模块发布。Service 借用存储和编解码器，通过可选 Auth 发布事件，不拥有或关闭这些组件。OAuth2 Access Token 使用自身的校验入口，不等同于 Auth.Login 签发的登录 Token。

## 当前支持的授权类型

当前实现支持 4 种 `GrantType`：

- `authorization_code`
- `refresh_token`
- `client_credentials`
- `password`

对应常量：

```go
oauth2.GrantTypeAuthorizationCode
oauth2.GrantTypeRefreshToken
oauth2.GrantTypeClientCredentials
oauth2.GrantTypePassword
```

## 默认有效期

根据当前代码：

- 授权码：`10` 分钟
- Access Token：`2` 小时
- Refresh Token：`30` 天

授权码必须包含精确截止时间 `ExpiresAt`。缺少该字段时返回 `ErrInvalidAuthCode`，到期时返回 `ErrAuthCodeExpired`。存储键已过期消失时，服务端只能识别为无效授权码。

使用 `AtomicStorage` 时，授权码兑换和刷新令牌轮换会核对预检快照与 `GetAndDelete` 实际取出的字节。记录发生变化时，操作失败，已取出的记录不会自动恢复。仍在有效期内的已用授权码会保留使用标记，重复兑换返回 `ErrAuthCodeUsed`。普通存储按顺序执行读取和写入，无法提供跨实例的原子消费保证。

## 显式组合服务

使用独立 OAuth2 Manager 与 Service；auth 仅提供共享组件和可选事件发布。

<!-- dtoken-compile: oauth2 -->
```go
package main

import (
	"context"
	"fmt"

	"github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/oauth2"
)

func main() {
	auth, err := dtoken.NewBuilder().IsPrintBanner(false).Build()
	if err != nil {
		panic(err)
	}
	defer auth.Close()
	cfg := auth.Config()
	server, err := oauth2.NewDefaultOAuth2Server(cfg.AuthType, cfg.KeyPrefix, auth.Storage(), auth.Codec())
	if err != nil {
		fmt.Println(err)
		return
	}
	service := oauth2.NewService(server, auth)
	err = service.RegisterOAuth2Client(&oauth2.Client{
		ClientID:     "server-app",
		ClientSecret: "secret",
		GrantTypes:   []oauth2.GrantType{oauth2.GrantTypeClientCredentials},
		Scopes:       []string{"read"},
	})
	if err != nil {
		panic(err)
	}
	token, err := service.OAuth2Token(context.Background(), &oauth2.TokenRequest{
		GrantType:    oauth2.GrantTypeClientCredentials,
		ClientID:     "server-app",
		ClientSecret: "secret",
		Scopes:       []string{"read"},
	}, nil)
	if err != nil {
		panic(err)
	}
	fmt.Println(token.TokenType, token.ExpiresIn)
}
```

## 客户端模型

```go
client := &oauth2.Client{
	ClientID:     "web-app",
	ClientSecret: "secret",
	RedirectURIs: []string{"http://localhost:3000/callback"},
	GrantTypes: []oauth2.GrantType{
		oauth2.GrantTypeAuthorizationCode,
		oauth2.GrantTypeRefreshToken,
	},
	Scopes: []string{"read", "write", "profile"},
}
```

## 注册客户端

```go
err := service.RegisterOAuth2Client(&oauth2.Client{
	ClientID:     "web-app",
	ClientSecret: "secret",
	RedirectURIs: []string{"http://localhost:3000/callback"},
	GrantTypes: []oauth2.GrantType{
		oauth2.GrantTypeAuthorizationCode,
		oauth2.GrantTypeRefreshToken,
	},
	Scopes: []string{"read", "write", "profile"},
})
```

## 统一令牌入口

当前 `oauth2.Service` 提供统一入口：

```go
token, err := service.OAuth2Token(ctx, &oauth2.TokenRequest{
	GrantType:    oauth2.GrantTypeClientCredentials,
	ClientID:     "server-app",
	ClientSecret: "secret",
	Scopes:       []string{"read"},
}, nil)
```

## 授权码模式

### 生成授权码

```go
authCode, err := service.GenerateOAuth2AuthorizationCode(
	ctx,
	"web-app",
	"10001",
	"http://localhost:3000/callback",
	[]string{"read", "profile"},
)
```

这里会校验：

1. `clientID` 是否存在
2. `redirectURI` 是否在白名单中
3. scope 是否合法
4. `userID` 是否为空

### 交换 Token

```go
token, err := service.ExchangeOAuth2CodeForToken(
	ctx,
	authCode.Code,
	"web-app",
	"secret",
	"http://localhost:3000/callback",
)
```

### PKCE

客户端可以把授权码和 proof key 绑定起来。

```go
authCode, err := service.GenerateOAuth2AuthorizationCodeWithPKCE(
	ctx,
	"mobile-app",
	"10001",
	"myapp://oauth/callback",
	[]string{"read", "profile"},
	codeChallenge,
	oauth2.CodeChallengeMethodS256,
)

token, err := service.ExchangeOAuth2CodeForTokenWithPKCE(
	ctx,
	authCode.Code,
	"mobile-app",
	"secret",
	"myapp://oauth/callback",
	codeVerifier,
)
```

`codeChallengeMethod` 支持 `oauth2.CodeChallengeMethodPlain` 和 `oauth2.CodeChallengeMethodS256`。签发授权码时，传入 challenge 但省略 method 会将 `plain` 写入记录。兑换时，已存的 challenge 和 method 只存在其中一项会返回 `ErrInvalidAuthCode`。统一令牌入口 `OAuth2Token` 也可以通过 `TokenRequest.CodeVerifier` 处理 `authorization_code` 请求。

当前实现仍要求非空客户端密钥，PKCE 不替代客户端身份认证。verifier 和 `plain` challenge 必须为 43–128 个 ASCII 字符，仅允许 `A-Z`、`a-z`、`0-9`、`-`、`.`、`_`、`~`。S256 challenge 必须是 SHA-256 摘要的 43 字符无填充 base64url 编码。challenge 和 verifier 中的空白字符会被拒绝，不再自动裁剪。只提供 method 而没有 challenge，或为未启用 PKCE 的授权码提交 verifier，均会被拒绝。

返回的 `AccessToken` 结构包括：

```go
type AccessToken struct {
	Token        string
	TokenType    string
	ExpiresIn    int64
	RefreshToken string
	Scopes       []string
	UserID       string
	ClientID     string
}
```

## 客户端凭证模式

```go
token, err := service.OAuth2ClientCredentialsToken(
	ctx,
	"server-app",
	"secret",
	[]string{"read"},
)
```

适合服务与服务之间调用，没有用户参与。

## 密码模式

```go
validateUser := func(username, password string) (string, error) {
	if username == "admin" && password == "123456" {
		return "10001", nil
	}
	return "", fmt.Errorf("invalid credentials")
}

token, err := service.OAuth2PasswordGrantToken(
	ctx,
	"native-app",
	"secret",
	"admin",
	"123456",
	[]string{"read", "write"},
	validateUser,
)
```

当前实现要求必须传入 `validateUser`，否则会返回错误。

## 刷新 Access Token

```go
newToken, err := service.RefreshOAuth2AccessToken(
	ctx,
	"web-app",
	token.RefreshToken,
	"secret",
)
```

当前实现会：

1. 校验客户端凭证、授权类型及 refresh token 的归属
2. 按原授权范围和当前客户端白名单校验请求的 scopes
3. 创建新的令牌对
4. 消费旧 refresh token，存储支持时使用原子操作
5. 删除旧 access token 并返回新的令牌对

`RefreshOAuth2AccessToken` 保留原 scopes。需要缩小权限时，在 `OAuth2Token` 的 `GrantTypeRefreshToken` 请求中传入 `Scopes`。省略或传空 scopes 时保留原授权，非空 scopes 必须是原授权的子集。权限校验失败不会消费旧 refresh token。

## 校验 Access Token

```go
valid := service.ValidateOAuth2AccessToken(ctx, token.Token)

info, err := service.ValidateOAuth2AccessTokenAndGetInfo(ctx, token.Token)
```

## 撤销 Token

```go
err := service.RevokeOAuth2Token(ctx, token.Token)
```

撤销时会同时清理：

- access token
- 对应 refresh token

## Scope 校验

当前实现会在签发前校验 scope 是否属于客户端允许范围。如果客户端 `Scopes` 为空，则视为不限制。

授权码兑换和刷新也会重新检查当前客户端的 scope 白名单，授权码兑换还要求原回调地址仍在注册列表中。这些检查约束新的签发，不会追溯撤销已有 access token。

```go
client := &oauth2.Client{
	ClientID:     "web-app",
	ClientSecret: "secret",
	RedirectURIs: []string{"http://localhost:3000/callback"},
	GrantTypes: []oauth2.GrantType{
		oauth2.GrantTypeAuthorizationCode,
	},
	Scopes: []string{"read", "write", "profile"},
}
```

## 推荐接入方式

### 授权端

1. 用户先登录你自己的系统
2. 你的系统生成授权码
3. 再把授权码带回 client 的回调地址

### Token 端

1. client 携带 `grant_type`
2. server 调用 `OAuth2Token` 或各模式专用函数
3. 返回 `AccessToken` 结构

### 资源端

1. 从 `Authorization: Bearer xxx` 中取 token
2. 调用 `ValidateOAuth2AccessToken` 或 `ValidateOAuth2AccessTokenAndGetInfo`
3. 再按 `Scopes` 做资源权限判断

## 当前边界

当前 OAuth2 实现已经能覆盖常见授权场景，但也要注意：

1. 应用持有显式创建的 OAuth2Server 和 Service，根 Auth 不管理 OAuth2 服务
2. PKCE 已内建到授权码助手和统一令牌入口中，但客户端侧仍需要自行生成、保存和传递 `code_verifier`
3. Token introspection 端点没有内建 HTTP 封装，需要你在应用层自己写路由
4. 普通存储支持顺序兑换和刷新；跨服务实例的并发一次性消费依赖真正原子的 `adapter.AtomicStorage` 操作

## 相关文档

- [Nonce 防重放](../security/nonce_zh.md)
- [Refresh Token 指南](../security/refresh-token_zh.md)
- [登录认证](../core/authentication_zh.md)

## 撤销的存储开销

`Service.RevokeOAuth2Token` 与服务端 `RevokeToken` 共用一次访问令牌读取和解码，Service 复用该记录发布撤销事件。访问令牌与关联刷新令牌通过一次 `Storage.Delete` 调用删除，Redis 对应一条多键 DEL；不增加客户端读取，也不承诺所有自定义存储都能原子删除多个键。读取或删除失败时返回错误，不发布成功事件。
