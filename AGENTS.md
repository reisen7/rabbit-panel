# Rabbit Panel · Code as Docs

Rabbit Panel 使用 Go/Gin 管理 Docker，Vue 3 + TypeScript 前端嵌入单个可执行文件。支持独立运行和 Master/Worker 多节点部署。

## 如何修改代码

- 从业务入口追到实际实现和测试。把相同原因变更的代码和测试放在一起，不维护平行的项目说明、索引或知识库。
- 目录表达业务边界。router 根目录负责路由组和中间件，service 根目录仅保留构建兼容项。业务实现、路由注册和测试放进对应的二级包，相关的小功能可共用一个包；包内文件名省去重复前缀，各层不必一一对应。
- 名称说明意图：函数用动词和业务对象，判断用 Is / Has / Can / Needs / Should，数量标明单位。保留 ctx、err 等惯用短名；避免含义不明的布尔参数。
- 主流程按业务顺序编排，先处理异常，再走正常路径。将复杂条件命名为业务判断，分开决策、外部操作和失败恢复。避免为每行代码创建包装函数。
- 用具体类型区分外部输入、内部状态与输出，明确缺省、空集合、false 和零值的语义。规则尽量只实现一次；跨语言必须重复的规则用同一组测试输入校验。
- 前端页面、组件、API、状态和类型按业务放在 `src/features/<业务>/`，测试按相同业务分组。跨业务共用的组件和类型留在共享目录。
- Vue 组件负责展示和交互。可独立验证的转换、判断和校验写成纯函数；不要把领域逻辑放进通用工具集合。
- 保留失败步骤及原始错误，区分操作失败、恢复失败和清理告警。注释就近解释原因、兼容约束和容易误改的例外，不复述语句。
- 以“场景 + 预期行为”命名测试，覆盖正常、边界与失败路径。先锁定现有行为，再重构；行为变更单独评审。

## 审查提示

Go 业务文件约 200–400 行、Vue 组件约 200–350 行、函数约 15–50 行、主流程约 40 行以内。超过三层嵌套或四个参数时检查职责。仅作提示，不为凑行数拆文件；声明、模板与测试数据按可读性判断。

## 必须保留的约束

- 通过 App 注入服务和仓库，测试使用可替换的仓库接口。容器管理依赖 Docker socket。
- 保留 `//go:embed all:.dist`，否则会丢失下划线开头的 Vite 资源。缺失的 assets 文件返回 404，不回退到 SPA 首页。
- HTTPS 保持 HTTP/1.1，容器终端依赖 gorilla/websocket 升级。改动终端协议需联合验证 xterm.js。保留自签和外部证书的区分。
- 跨节点请求使用 NewNodeHTTPClient，反向代理复用 NodeTransport。保留节点认证、目标路由和 TLS 策略。Worker 的 JWT_SECRET 与 NODE_SECRET 须与 Master 一致，保持节点时钟同步。

## 开发与验证

- `frontend/`：`npm ci`（首次安装），`npm run dev`（端口 3000）。默认代理到 HTTP 3958；HTTPS 后端用 `RABBIT_DEV_BACKEND=https://localhost:3958`。
- `backend/`：先确保存在 .dist（在 frontend 执行 `npm run build`），再用 `go run main.go`。按需设置 `TLS_ENABLED=true` 或 `RABBIT_UPDATE_CHECK_DISABLED=true`。
- 后端验证：`go test ./...`、`go vet ./...`。前端验证：`npm run test`、`npm run build`。先跑受影响测试，再跑相关全量检查；报告实际结果和未验证项。
- 根目录：`./rabbit.sh build`，跨平台用 `./rabbit.sh build all`。已构建前端时可加 `--skip-frontend`。

## 子代理分工约定

- 日常代码实现、常规批量重构时，自动委派给 `codex/gpt-6.2-sol`（`reasoningEffort: high`），主代理负责审查改动、核对验证结果并汇报。
- 复杂功能设计、高风险改动、深度代码审查，或 `codex/gpt-6.2-sol` 处理不理想时，委派给 `codex/gpt-6.3-astra`（`reasoningEffort: high`）。
- 涉及前端页面 UI / 交互实机验收时，自动委派给 `opencode/deepseek-v4.1-flash-free`（`variant: max`）。
- 极小的审查修复（几行以内）可由主代理直接完成，除非用户明确指定委托。
- 若指定模型不可用，先说明情况，不要静默切换或回退到其他模型。

## Bug 与 Issue 流程

- 发现 Bug 或待修复问题时，先在 GitHub 仓库创建对应的 Issue（记录现象、复现步骤与根因），再开展修复。
- 修复提交信息中注明 `Fixes #<编号>`（或 `Closes #<编号>`），推送/合入默认分支后自动关联并关闭对应 Issue。
- 若当前环境未安装或未登录 `gh` CLI（无权创建 Issue），先向用户说明，不要静默跳过。
