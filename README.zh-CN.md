# YiJian

[English](./README.md) | **中文**

开源的胚系（遗传病）生物信息分析与变异解读全栈产品。本仓库统一承载 Next.js 前端（`web/`）、融合了遗传核心业务的 Go 单二进制后端（`server/`，编译期基于通用内核框架 [Octopus](https://github.com/SchemaBio/Octopus) 装配 `yijian-server`）以及社区自部署配置（`deploy/`）。

## 仓库目录结构

- `web/` — Next.js 16 遗传病前端应用（DuckDB-WASM、IGV、变异审核与报告界面）
- `server/` — Go 遗传病特化后端（`cmd/yijian-server`），通过 `Octopus/pkg/app` + `internal/germline` 插件构建单二进制（涵盖家系模型、7 类遗传变异，以及基于 Octopus AI Runtime 内置的 ACMG/CNV/实验性 SVC v4 与 HPO 评估，并完整保留存量 `octopus` 数据库原地无损升级钩子）
- `deploy/` — 开源自部署 Docker Compose 配置（保持 `postgres18-data` 卷与 `octopus` 库名兼容，支持原地平滑升级）

采用 [Apache License 2.0](./LICENSE)。

## 详细部署和使用指南

[部署指南](https://www.schema-bio.com/en/docs/yijian/deployment)


[使用指南](https://www.schema-bio.com/en/docs/yijian/user-guide)


## 使用边界

本仓库是开源、可自部署的版本。部署者自行决定使用场景、工作流、数据保留和结果用途，并负责输入数据授权、安全保护、结果验证、人员资质以及适用的法律和监管要求。

软件及其输出不自动构成经过验证的医疗产品或诊断结论。若用于受监管场景，由部署者完成必要验证与手续。Apache 许可不替代这些要求，本说明也不在许可之外新增用途限制。

## 包含的功能

- 概览、样本列表、家系管理
- 测序文件数据中心
- 任务中心：创建任务、查看运行、浏览变异、质控、IGV 和报告
- 历史检出
- 流程中心：流程、基因列表、BED 文件、CNV 基线、报告服务
- 平台管理与权限设置（平台管理员）
- 用于整理证据、筛选研究候选的 AI 辅助

CNV 基线校正任务（`baseline_fix`）产出的是基线资源，不是解读报告。这类任务的详情路由返回 404。

## 环境要求

- Node.js 22 与 pnpm 9.15.9（`web/`）
- Go 1.25+（`server/`）
- PostgreSQL 18（本地或通过 `deploy/docker-compose.yml` 启动）

## 本地开发

```sh
# 1. 启动遗传病 Go 后端（server/）
cd server
go test ./...
go run ./cmd/yijian-server

# 2. 启动 Next.js 前端（web/）
cd web
cp .env.example .env.local
pnpm install
pnpm dev
```

完整自部署说明见 [`deploy/README.md`](./deploy/README.md)。

## 配置

YiJian 需要 API 地址和后端类型。开源版的后端是 `octopus`。

```env
# Docker 运行时
YIJIAN_API_URL=/api
YIJIAN_BACKEND=octopus

# Next.js 本地开发
NEXT_PUBLIC_API_URL=http://localhost:8080/api
NEXT_PUBLIC_BACKEND=octopus
```

旧部署可能仍设置 `YIJIAN_BACKEND_FLAVOR`。新配置应使用 `YIJIAN_BACKEND`。

任务详情路由会在服务端核验任务。一体化 `all` 模式下容器默认经回环访问 `http://127.0.0.1:3000/api`；拆分部署或自定义网络/端口时，设置仅服务端使用的 `YIJIAN_SERVER_API_URL`，不要填写浏览器里的 localhost 地址。

其他运行时配置，默认值来自 `.env.example` 和 `docker-entrypoint.sh`：

| 变量 | 默认值 | 作用 |
| --- | --- | --- |
| `YIJIAN_DEFAULT_LOCALE` | `zh-CN` | 部署默认语言 |
| `YIJIAN_UPLOAD_ORIGINS` | 空 | 额外允许的上传来源 |
| `YIJIAN_PASSWORD_RESET_ENABLED` | `false` | 密码重置 |
| `NEXT_PUBLIC_PASSWORD_HASH_ENABLED` | `false` | 客户端密码哈希，构建镜像时写入 |
| `NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED` | `true` | 隐私同意，构建镜像时写入 |
| `NEXT_PUBLIC_ASSESSMENT_OPTIMIZED` | `false` | 初评缓存、流水线和索引优化开关；构建参数，修改后须重建镜像，验收前保持关闭 |

`NEXT_PUBLIC_DEV_MOCK_AUTH=true` 会被生产镜像拒绝。

## Docker

YiJian 构建为**单镜像、单端口**统一交付物（`schemabio/yijian`），内置基于 Octopus 框架的 Go `yijian-server` 后端、Next.js 前端与 MiniWDL。默认 `all` 模式下由 Go 独占对外 `:3000` 端口（`/api/*` 与 `/health` 直出，其余页面透传容器内回环 `127.0.0.1:3001` 的 Next.js），无需额外暴露后端 `8080` 端口：

```sh
docker build -t schemabio/yijian:latest .
docker run -p 3000:3000 \
  -e YIJIAN_RUN_MODE=all \
  -e DB_DSN="..." \
  -e JWT_SECRET="..." \
  schemabio/yijian:latest
```

支持通过 `YIJIAN_RUN_MODE` 切换 `all`（默认，单端口一体化自部署）、`web` 或 `server`（用于 SaaS 模式下配合 Cuttlefish 网关拆跑）。入口脚本会根据环境变量生成 `web/public/runtime-config.js`，因此 API 地址、后端、上传来源、密码重置和默认语言都可以不重新构建镜像而修改。镜像默认以非 root 用户（UID 1000）运行。

## 界面语言

支持简体中文（`zh-CN`）、通用繁体中文（`zh-Hant`）、英语（`en`）和拉美西班牙语（`es-419`）。

在“设置 → 个人设置 → 界面语言”选择语言并保存。偏好通过当前网站的 `yijian-locale` Cookie 保存一年，退出登录后保留，不跨设备同步。

Docker 默认语言由 `YIJIAN_DEFAULT_LOCALE` 设置，未设置时为 `zh-CN`。同一镜像支持四种默认语言；修改后重建容器即可，无需重建镜像。已有浏览器偏好优先于部署默认值，不根据浏览器语言自动选择。

本地开发使用 `NEXT_PUBLIC_DEFAULT_LOCALE`。

样本资料、报告正文、AI 输出及原始文件保持原文。

## 验证

```sh
pnpm test
pnpm typecheck
pnpm build
node scripts/check-i18n.cjs
```

反向代理、TLS 与公网访问控制由部署者负责。

## 自部署账户管理与隐私

平台管理员在“平台管理”中创建账户、分配平台管理员或普通用户角色，并启用、停用或删除账户。管理员创建的账户立即可登录；当前 Octopus 后端也允许自行注册普通账户。已有待审核账户仍可在管理页审核。个人资料、界面语言和密码在“个人设置”中修改；旧权限管理链接会跳转到平台管理。

隐私页说明本实例由部署者提供服务。部署者应补充自身主体信息、联系方式、数据存放区域、保留与删除规则及外部服务配置，不应把通用说明当作已经完整披露的实例政策。账户删除与隐私请求由本实例管理员处理。顶部 GitHub 按钮指向本仓库；请勿在公开问题区提交个人资料、样本或凭据。

### 自部署业务权限

平台管理员可在「平台管理」中逐项分配九项业务权限，管理员始终拥有全部权限。新建、自行注册及已有普通账户默认只读。所有用户均可浏览、查询和下载本实例共享的业务数据；获得对应权限后，可以管理其他本地用户创建的资源。个人偏好和账户凭据仍然独立。

统一 `yijian` 容器启动时会自动执行数据库迁移。授权变更对后续接口请求立即生效，无需重新登录；窗口重新获得焦点或遇到权限拒绝时，界面会刷新授权。撤权不会停止已经运行的任务。

## VCF2Anno

支持以 VCF 为输入的 SNP/InDel 注释，hg19 和 hg38 共用工作流。输入、部署、配置及验证见 [VCF2Anno 接入说明](docs/VCF2ANNO.md)。完整部署见 [自部署指南](./deploy/README.md)。
