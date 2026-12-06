# 控制台单点登录

`appsettings.json` 顶层的 `default_login` 控制登录页默认跳转，取 `"cas"`、`"oidc"` 或 `""`（显示登录方式）。指定的服务必须启用。两个服务可以同时启用；`/login?skipsso=true` 仅供用户手动访问以跳过自动跳转。这个选项不禁用本地密码登录。

启用 `oidc.enabled` 并填写签发方的 `issuer`、`client_id`、`client_secret` 与控制台外部地址 `public_url`。在提供方登记精确回调地址 `<public_url>/api/auth/oidc/callback`，启用授权码流程和 PKCE S256，允许 `openid profile email`。登录入口为 `/api/auth/oidc/login`。请求使用服务发现和签名验证，会话寿命取 `admin.max_age_seconds`。OIDC 退出先清除控制台会话，再通过浏览器访问服务发现中的 `end_session_endpoint`，由 Casdoor 清除当前浏览器的登录会话。退出后回到 `/login` 并遵循 `default_login`；使用已登记的登录回调地址，无需新增白名单项。登录和回调须落在同一服务进程，重启后需重新发起未完成的登录。

`oidc.username_claim` 默认 `preferred_username`；请选择由可信身份服务分配、不可由用户自行冒用、与 CAS 用户名一致的字段。首次 OIDC 登录按用户名精确匹配已有 CAS 账号并直接绑定，不需确认或手工映射。UID、角色和停用状态不变；CAS 身份保留。此后 OIDC 以签发方和 `sub` 识别账号。仅大小写不同、同名本地账号、已有其他 OIDC 绑定或账号已停用时拒绝登录，不另建账号。邮箱不用于匹配。控制台及 API 不提供解绑操作。

没有匹配账号时，`oidc.auto_create_users` 决定是否建档，`oidc.default_role` 仅用于新用户，默认 `3`（普通用户）。切换期间如需确保用户名配置不一致时也不会产生新账号，可先关闭自动建档；已有 CAS 账号仍能自动绑定。
