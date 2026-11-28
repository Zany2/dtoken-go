# Redis Storage Guide

[中文文档](../integration/redis-storage_zh.md) | English

## Overview

The current Redis storage implementation is located at:

- `storage/redis`

There are only 3 public constructors:

1. `redis.NewStorage(url string)`
2. `redis.NewStorageFromConfig(cfg *redis.Config)`
3. `redis.NewStorageFromClient(client *goredis.Client)`

## Installation

```bash
go get github.com/Zany2/dtoken-go/storage/redis
go get github.com/redis/go-redis/v9
```

## Usage

Examples use dt for the root package, redis for storage/redis, goredis for github.com/redis/go-redis/v9, and time from the standard library. URL and config constructors issue PING; existing-client injection does not. Atomic read/delete uses GETDEL and requires Redis 6.2+. Optional UpdateStorage uses SET XX KEEPTTL to replace existing values without changing expiration or creating missing keys. Caller-supplied storage remains caller-owned if Build fails; after success, Auth owns it by default.

### Option 1: Redis URL

```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "github.com/Zany2/dtoken-go/storage/redis"
)

func main() {
    storage, err := redis.NewStorage("redis://localhost:6379/0")
    if err != nil {
        panic(err)
    }

    auth, err := dt.NewBuilder().
        Storage(storage).
        Build()
    if err != nil {
        _ = storage.Close()
        panic(err)
    }
    defer auth.Close()
}
```

### Option 2: Structured Config

```go
storage, err := redis.NewStorageFromConfig(&redis.Config{
    Host:         "127.0.0.1",
    Port:         6379,
    Password:     "",
    Database:     0,
    PoolSize:     20,
    DialTimeout:  5 * time.Second,
    ReadTimeout:  3 * time.Second,
    WriteTimeout: 3 * time.Second,
    PoolTimeout:  4 * time.Second,
})
if err != nil {
    panic(err)
}

auth, err := dt.NewBuilder().
    Storage(storage).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

### Option 3: Reuse an Existing go-redis Client

```go
rdb := goredis.NewClient(&goredis.Options{
    Addr:     "127.0.0.1:6379",
    Password: "",
    DB:       0,
})

storage := redis.NewStorageFromClient(rdb)

auth, err := dt.NewBuilder().
    Storage(storage).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

`NewStorageFromClient` wraps the supplied client without changing its connection settings. `Storage.Close()` closes that client, and a Manager owns injected storage by default. For a client shared elsewhere, use caller-owned storage through `ComponentOwnership{Storage: false, Logger: true, Pool: true}` and close it once after all users stop; see [Multi-Auth Systems](../core/multi-auth.md).

## Config Fields

Current `redis.Config` fields:

| Field | Description |
|------|------|
| `Host` | Redis host |
| `Port` | Redis port |
| `Password` | Redis password |
| `Database` | DB index |
| `PoolSize` | pool size |
| `DialTimeout` | TCP dial timeout (`time.Duration`) |
| `ReadTimeout` | Redis read timeout (`time.Duration`) |
| `WriteTimeout` | Redis write timeout (`time.Duration`) |
| `PoolTimeout` | connection-pool acquisition timeout (`time.Duration`) |
| `OperationTimeout` | per-operation context timeout (`time.Duration`); values `<= 0` use the 3-second default in `NewStorageFromConfig` |

`NewStorage` also uses a 3-second per-operation timeout. `NewStorageFromClient` leaves this wrapper disabled, so the caller's context controls each operation.

## Using It With DToken

```go
storage, err := redis.NewStorage("redis://localhost:6379/0")
if err != nil {
    panic(err)
}

auth, err := dt.NewBuilder().
    Storage(storage).
    TokenName("dtoken").
    Timeout(2 * 60 * 60).
    ActiveTimeout(30 * 60).
    AutoRenew(true).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

Login state, session data, permissions, and roles use Redis. Nonce, OAuth2, Ticket, and ShortKey reuse this backend only when explicitly composed with auth.Storage(), auth.Codec(), and the same namespace.

## Redis Key Structure

Core storage keys use a unified format. Namespace components are escaped independently; see [Namespace Rules](../reference/configuration.md#namespace-rules).

```text
encoded KeyPrefix + encoded AuthType + v2: + businessPrefix + businessID
```

With default configuration:

```text
KeyPrefix = dtoken:
AuthType  = auth:
```

Common key examples:

```text
dtoken:auth:v2:token:{token}                         -> lightweight identity/state mapping
dtoken:auth:v2:token-detail:{accessID}               -> fixed-field details
dtoken:auth:v2:token-extra:{accessID}                -> Extra
dtoken:auth:v2:session:{loginID}                     -> session info
dtoken:auth:v2:renew:{token}                         -> renew interval marker
dtoken:auth:v2:active:{token}                        -> active-timeout marker
dtoken:auth:v2:disable:{loginID}                     -> account disable info
dtoken:auth:v2:disable:service:{loginID}:{service}   -> service disable info
dtoken:auth:v2:disable:device:{loginID}:{device}     -> device disable info
dtoken:auth:v2:oauth2:client:{clientID}              -> OAuth2 client
```

### Multiple Auth Systems

Multiple auth systems are isolated by `AuthType`. The same Redis DB may contain:

```text
dtoken:user-auth:v2:token:{token}
dtoken:user-auth:v2:session:{loginID}

dtoken:admin-auth:v2:token:{token}
dtoken:admin-auth:v2:session:{loginID}
```

The same `loginID` under different `AuthType` values is independent. Tokens, sessions, permissions, roles, disable data, and OAuth2 data are all separated by auth type.

### Test Prefix

`tests/gin_core_flow` uses a random prefix for each fixture, isolating independent test processes:

```text
dt-gcf-<32 hexadecimal characters>:
```

During cleanup, it deletes only keys under the current prefix:

```text
dt-gcf-<this fixture's 32 hexadecimal characters>:*
```

It does not clear the whole Redis DB.

## Current Storage Capabilities

The Redis adapter currently implements:

- `Set`
- `Get`
- `GetAndDelete`
- `SetIfAbsent`
- `Delete`
- `Exists`
- `Keys`
- `Expire`
- `TTL`
- `Clear`
- `Ping`
- `Close`
- `GetClient`

## Important Notes

### No Redis Builder API

There is **no** `redis.NewBuilder()` API in the current package. Older documentation that mentions it is outdated.

### NewStorageFromClient Only Accepts *redis.Client

The current signature is:

```go
func NewStorageFromClient(client *goredis.Client) *Storage
```

That means:

1. a standard standalone `*redis.Client` works directly
2. Redis Cluster and Sentinel are not exposed through a ready-made adapter entry in this package
3. if you need another client shape, you should add your own `adapter.Storage` implementation

### Missing Keys Are Not Treated As Errors

Current behavior:

- `Get()` returns `nil, nil` when the key is missing
- `GetAndDelete()` also returns `nil, nil` when the key is missing
- `Expire()` returns `ErrKeyNotFound` when the key does not exist

## Quick Health Check

```go
ctx := context.Background()

if err := storage.Ping(ctx); err != nil {
    panic(err)
}

client := storage.GetClient()
_ = client
```

## Best Practices

1. start with memory storage in development and switch to Redis for integration or production
2. configure pool size and timeouts explicitly in production
3. JWT style still uses server-side storage, so Redis remains useful
4. close the underlying client on graceful shutdown when you own the client lifecycle

## Related Documentation

- [Authentication Guide](../core/authentication.md)
- [JWT Guide](../security/jwt.md)
- [OAuth2 Guide](../security/oauth2.md)
- [Core Flow Testing](../integration/core-flow-testing.md)
