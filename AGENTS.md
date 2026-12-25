# Rabbit Panel · Code as Docs

Rabbit Panel manages Docker with Go/Gin and embeds its Vue 3 + TypeScript frontend into a single binary. It supports standalone deployments and Master/Worker multi-node clusters.

## How to Modify Code

- Trace from the business entry point to the actual implementation and tests. Keep code and tests that change for the same reason together; do not maintain parallel project docs, indexes, or knowledge bases.
- Directories express business boundaries. The `router` root handles route groups and middleware; the `service` root keeps only build-compatibility shims. Place business logic, route registration, and tests in their corresponding subpackages; closely related small features may share a package. Omit redundant prefixes from filenames inside a package; layers do not need a 1:1 file mapping.
- Names communicate intent: use verbs plus business nouns for functions, `Is` / `Has` / `Can` / `Needs` / `Should` for predicates, and include units on quantities. Keep idiomatic short names such as `ctx` and `err`; avoid opaque boolean parameters.
- Structure main flows in business order: handle errors and edge cases first, then follow the happy path. Name complex conditions as business predicates, and separate decision logic, external side effects, and failure recovery. Avoid creating wrapper functions for single lines of code.
- Use concrete types to separate external input, internal state, and output, making defaults, empty collections, `false`, and zero values explicit. Implement each rule once where possible; when a rule must be duplicated across languages, validate both sides with the same test inputs.
- Organize frontend pages, components, APIs, stores, and types by domain under `src/features/<domain>/`, and mirror that grouping in tests. Keep cross-domain components and types in shared directories.
- Vue components handle presentation and interaction. Extract independently verifiable transformations, predicates, and validations into pure functions; do not dump domain logic into generic utility bags.
- Preserve the failing step and original error, distinguishing operation failures, recovery failures, and cleanup warnings. Place comments next to the code to explain rationale, compatibility constraints, or fragile exceptions—never restate code.
- Name tests as `<scenario> + <expected behavior>`, covering happy paths, boundaries, and failure paths. Lock existing behavior before refactoring; review behavior changes separately.

## Review Guidelines

Aim for ~200–400 lines per Go business file, ~200–350 lines per Vue component, ~15–50 lines per function, and ~40 lines for main flows. Check responsibilities when nesting exceeds 3 levels or parameters exceed 4. These are guidelines, not hard limits—do not split files solely to hit line counts; judge declarations, templates, and test fixtures by readability.

## Non-Negotiable Invariants

- Inject services and repositories through `App`, and keep repository interfaces replaceable for tests. Container management depends on the Docker socket.
- Preserve `//go:embed all:.dist` so Vite assets starting with underscores are not lost. Missing files under `assets/` must return 404 rather than falling back to the SPA index page.
- Keep HTTPS on HTTP/1.1 because container terminals rely on `gorilla/websocket` upgrades. Changes to the terminal protocol must be verified end-to-end with `xterm.js`. Preserve the distinction between self-signed and external certificates.
- Use `NewNodeHTTPClient` for cross-node requests and reuse `NodeTransport` in the reverse proxy. Preserve node authentication, target routing, and TLS policies. Worker `JWT_SECRET` and `NODE_SECRET` must match Master, and node clocks must stay synchronized.

## Development & Verification

- `frontend/`: `npm ci` (first install), `npm run dev` (port 3000). Proxies to HTTP 3958 by default; set `RABBIT_DEV_BACKEND=https://localhost:3958` for an HTTPS backend.
- `backend/`: ensure `.dist` exists first (run `npm run build` in `frontend/`), then run `go run main.go`. Set `TLS_ENABLED=true` or `RABBIT_UPDATE_CHECK_DISABLED=true` as needed.
- Backend checks: `go test ./...`, `go vet ./...`. Frontend checks: `npm run test`, `npm run build`. Run targeted affected tests first, then the relevant full checks; report actual results and anything left unverified.
- Repo root: `./rabbit.sh build` (`./rabbit.sh build all` for cross-platform builds). Pass `--skip-frontend` if the frontend is already built.

## Subagent Division of Labor (Tiered Lightweight Workflow)

Choose the lightest workflow that fits the task risk—do not run heavy multi-pass pipelines on routine changes:

- **L1 — Light Tasks** (small fixes, copy/i18n, routine UI tweaks, unit tests, single-module edits):
  - Implement directly by the coordinator (or a single focused delegate to `pi/ds/deepseek-flash`, `thinking: high`, max 3–5 files) → run targeted tests immediately → quick coordinator diff check → done. No separate planner or reviewer subagent.
- **L2 — Standard Features** (multi-file business features, standard UI + API wiring):
  - Coordinator writes a concise contract (no multi-thousand-word planning report) → implement in small chunks (~5–10 files), running targeted tests after each chunk → at most **1 focused review pass** by `codex/gpt-6.3-astra` (`reasoningEffort: high`) gating **Critical / High** issues only → coordinator applies fixes and verifies full checks. No second full re-review round unless a Critical security/data-loss defect was rewritten.
- **L3 — High-Risk / Security / Protocol Changes** (auth, secret redaction, cross-node proxy/routing, destructive operations, complex parsers/serializers):
  - Keep core security/protocol logic directly with the coordinator or `codex/gpt-6.3-astra` (`reasoningEffort: high`) so it is written right the first time instead of iterating with a weaker model → 1 redline review pass + automated regression tests.
- **Fast Stop-Loss Rules**:
  - **Gate on Critical / High**: Fix small Medium/Low review findings directly in a few lines; never launch a full rework + re-review cycle for minor nits.
  - **Small Batches**: Land and verify independent sub-features incrementally (~5–10 files) rather than accumulating 30–40 files before first verification.
  - **Fast Takeover**: If `pi/ds/deepseek-flash` (`thinking: high`; fallback `opencode/deepseek-v4.1-flash-free`, `variant: max` only with user notice) returns empty once or stalls on the same compile/test error once, the coordinator or `codex/gpt-6.3-astra` (`reasoningEffort: high`) takes over immediately instead of retrying repeatedly.
- **Model Availability Rule**: If a designated model is unavailable or out of quota, inform the user first; never silently switch or fall back to another model.

## Bug & Issue Workflow

- For real bugs in released/pushed code or non-trivial defects, create a corresponding GitHub Issue first (documenting symptoms, reproduction steps, and root cause) before starting the fix, and reference `Fixes #<number>` (or `Closes #<number>`) in the fix commit message.
- Skip creating GitHub Issues for minor fixes, typos, styling tweaks, or issues found locally during pre-push verification of in-flight changes—fix and commit them directly.
- If `gh` CLI is not installed or authenticated (no permission to create issues), notify the user instead of silently skipping.

## Release & Changelog Workflow

- Releases require explicit user approval and version confirmation; never tag or trigger a release without confirmation.
- **English-Only Documentation & Commit Rule**: `.doc/CHANGELOG.md`, `AGENTS.md`, GitHub Release notes, and all Git commit messages must be written in English. `README.md` defaults to English with a matching Chinese `README.zh-CN.md`.
- **Update Changelog Before Tagging**: Before every release, add the new version entry at the top of `.doc/CHANGELOG.md` in English using the heading format `## vX.Y.Z (YYYY-MM-DD)` (required by the release-note extraction scripts), commit and push it to `main`, and only then create an annotated tag (`git tag -a vX.Y.Z -m "Release vX.Y.Z"`) on that commit and push the tag to trigger `release.yml`.
- Online docs (`docs/`) link directly to GitHub Releases for the changelog; do not maintain duplicate changelog pages under `docs/`.
