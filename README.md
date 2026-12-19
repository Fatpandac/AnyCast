# AnyCast
A generator for creating podcasts from Bilibili and YouTube playlists.

## Go 服务（macOS / Linux）

**已有 Python 部署：** 停止旧服务和自动拉起机制，在原 `database.db` 所在目录执行 `./dist/anycast`。确保 `config.yaml` 也在该目录，保留 `downloads/`、`inbox-media/`、Cookie 路径及原环境变量。Go 启动时自动补齐缺失的表和列，沿用原订阅地址、节目 ID 和文件名，无需导入。不要同时运行两个版本。

**新安装：** 复制 `config.yaml.example` 为 `config.yaml`，修改订阅并设置 `ANYCAST_ADMIN_PASSWORD`。启动时自动创建数据库。

```sh
CGO_ENABLED=0 go build -trimpath -o dist/anycast .  # 源码构建，需 Go 1.26.5+
./dist/anycast
```

React 后台和油猴脚本已嵌入二进制。下载需要带 EJS 的 `yt-dlp >= 2026.10.26`、Node.js、`ffmpeg` 和 `ffprobe`。不支持自定义 `yt_dlp_options.paths`、`outtmpl` 或非 M4A 后处理。Go 版通过替换二进制更新，`uv run anycast` 和 Git 在线安装器仅适用于旧 Python 版。

## 已实现功能

- 从 `config.yaml` 里的 `podcasts` 列表拉取 Bilibili 或 YouTube 视频
- 仅下载音频（`only_audio`）并落库
- 自动生成 RSS（以播客 `name` 作为路径）

## 视频收件箱：手动挑选视频，共用一个 RSS

这条订阅不依赖播放列表配置。打开 **管理后台 → 视频收件箱**，粘贴单个 YouTube 或哔哩哔哩视频链接；首次添加就会开始排队下载。播客客户端只需订阅一次 `<服务根地址>/inbox/feed.xml`。队列保存在 SQLite 中，服务重启会继续；只有 M4A 下载完整后才发布。相同视频不会重复发布。只有明确失败的任务才显示「重试」；同一次失败最多重新入队一次。

- 支持 YouTube 的 watch、youtu.be、Shorts 和 live 视频链接，以及哔哩哔哩 BV/av 视频页（保留 `?p=N` 分 P）。请将短链跳转为视频页后再提交。播放列表、合集和任意网站地址不会入队。
- 手动添加使用现有管理员登录，无需额外令牌。可打开 `/inbox?url=<编码后的视频地址>` 预填表单，再点击「加入播客」。GET 不创建下载，避免链接预览和浏览器预取误触。
- Go 版两个平台均使用外部 `yt-dlp`（>= 2026.10.26）；旧 Python 版哔哩哔哩使用 `bilix`。两者都需要 `ffmpeg`；未配置认证时可下载公开视频。请只添加有权保存的内容，不绕过访问控制。单进程服务串行处理，失败原因可从后台运行日志查看。外部 yt-dlp 日志行会标注收件箱任务或订阅下载及子进程 ID，便于区分并行任务。
- 收件箱是公开的只读订阅，音频保存在服务工作目录的 `inbox-media/`，不会按播放列表的保留数量清理。不要把不宜公开的内容加入对外提供的服务。

### 油猴一键安装与令牌管理

1. 启用 Tampermonkey，以 **HTTPS** 打开 AnyCast 后台（本机可用 `http://127.0.0.1:端口` 或 `http://localhost:端口`），进入「视频收件箱 → 安装油猴脚本」。
2. 在 Tampermonkey 确认安装，返回刚才的收件箱页面。服务地址和专用令牌会自动配置，无需复制粘贴；如果页面没有自行完成配置，刷新这一个收件箱标签页。安装链接及脚本内容均不包含令牌。
3. 打开 YouTube 或哔哩哔哩视频页，点击右下角「＋ 加入播客」。脚本仅向配对的 AnyCast 提交视频；打开视频页面不会自动提交。
4. 在「设置 → 安全设置 → 收件箱令牌」可查看生成时间并注销。注销立即阻止该令牌继续提交，不影响已入队或已发布的内容；注销后请重新安装并配对脚本。

使用 Cloudflare Tunnel 时，先在安全设置中绑定公开域名，详见下文。安装脚本与配对必须在绑定域名的同一已登录标签页完成。

### 快捷 URL / 旧版客户端

已有脚本、快捷指令或自动化仍可使用服务环境变量 `ANYCAST_INBOX_TOKEN`（至少 32 字符；可用 `openssl rand -hex 32` 生成）。设置页只显示是否启用；要注销旧令牌，请更换或移除此环境变量后重启服务。旧版手动配置脚本仍位于 `/inbox/anycast.user.js`。不要把令牌或后台密码放在 URL 里。

对 `/api/inbox/add?url=<URL 编码后的视频地址>` 发 **POST**，使用 `Authorization: Bearer <专用令牌>`。例如（安装支持 `--url-query` 的 curl）：

```sh
curl -X POST --url-query 'url=https://www.youtube.com/watch?v=VIDEO_ID&list=EXAMPLE' \
  -H "Authorization: Bearer $ANYCAST_INBOX_TOKEN" \
  'https://pod.example.com/api/inbox/add'
```

成功返回 HTTP 202 和条目的 `id`、`source_url`、`status`。令牌未设置或不正确时返回 401；不支持的视频链接返回 422。重复请求返回原有状态（失败条目会重新入队）。

## 管理后台

默认凭据为 `admin / adminadmin`。服务配置中的 `0.0.0.0` 是监听地址，不能作为浏览器访问地址；本机请访问 `http://127.0.0.1:8001/`（端口以 `config.yaml` 为准）。首次使用后请立即在后台「设置 → 管理员密码」修改密码（至少 12 位），或通过环境变量设置初始密码：

```bash
export ANYCAST_ADMIN_PASSWORD='请替换为强密码'
# 可选，默认用户名为 admin
export ANYCAST_ADMIN_USERNAME='admin'
uv run anycast
```

后台修改密码后立即生效，无需重启；新密码只以加盐 PBKDF2 哈希保存在本机 `config.yaml` 的 `admin.password_hash`，优先于环境变量。如忘记密码，可停机后手动删除该字段，重启后使用环境变量密码（或默认密码）登录并立即重新设置。请勿将 `config.yaml` 分享给他人。

后台可以查看播客及已下载集数；点击播客名称可查看下载记录、内容简介、来源链接并在线播放或下载音频；也可以添加播客、移除播客配置。更新 YouTube Cookie 后，可在对应播客行点击「立即更新」异步重新拉取，进度和错误可在「设置 → 运行日志」查看；同一播客的更新任务不会并发执行。添加或移除后定时任务会立即同步；移除不会删除下载文件和历史记录。后台写入 `config.yaml` 时会保留配置值，但 YAML 中的手写注释不会保留。

设置页「运行日志」读取应用自行保存的 `logs/anycast-runtime.log`，默认显示最新 100 行，页面打开期间每 3 秒拉取新增内容（不用刷新页面），向上滚动时每次再加载 100 行旧日志。日志包含调度、下载和错误信息，按 10 MiB × 6 个文件轮转，超出容量的旧日志不可再查看；不再读取 `anycast.log`，已有的旧日志也不会自动导入。日志可能包含来源地址等敏感信息，请仅向可信管理员开放后台。

管理界面使用 React、shadcn/ui 和 Tailwind CSS，前端依赖统一由 pnpm 管理。仓库已包含可直接运行的构建产物；修改前端时使用：

```bash
pnpm install
pnpm dev       # 开发服务器，API 默认代理到 127.0.0.1:8001
pnpm test
pnpm build     # 生产文件输出到 src/admin_static
```

### Cloudflare Tunnel 和绑定域名

1. 在 AnyCast「设置 → 安全设置 → 绑定域名」填 Tunnel 对外的 HTTPS 地址，例如 `https://pod.example.com`。仅填协议、域名和可选端口，不加路径、查询参数或账号。保存后立即生效，不修改服务的局域网监听地址、Cloudflare Tunnel 或 DNS。
2. Tunnel 的公开主机名应指向已经运行的 AnyCast HTTP 地址。请保留原始 `Host`，不要把 Cloudflare 的 `HTTP Host Header` 覆盖为局域网 IP 或 localhost。绑定后，Passkey 和脚本根据设置中的 HTTPS Origin 识别外部地址；不会用客户端自报的转发头当作授权依据。参见 [Cloudflare Tunnel 原站参数](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/origin-parameters/)。
3. 在绑定域名登录，再到「安全设置 → Passkey 登录」注册（先改默认密码），或到视频收件箱安装油猴脚本。局域网后台里的域名入口会把你带到对应公网页面；Passkey 不会在局域网页面发起。油猴菜单的「打开视频收件箱」和提交请求会使用安装时配对的域名。换域名后请重新安装并配对；旧脚本不会自动把令牌发往新站点。收件箱的 RSS 和音频链接也使用绑定域名。
4. 更换或清空域名会使旧 Passkey 会话失效，密码登录（`/basic`）始终可用。不同主机名要重新注册；原主机名的 Passkey 不会被删除，切换回去可继续使用。只改同一主机的端口不必重注册，但要重新登录。多进程部署仍需共享挑战存储（当前 Passkey 仅支持单 worker）。

配置以 `admin.public_origin` 为准，缺少该字段时沿用旧的 `admin.passkey_origin`；明确留空会取消绑定。未绑定时收件箱保留原来的本机回环 HTTP／HTTPS 安装路径，旧版环境变量令牌和手动配置脚本不受影响。公网部署请先替换默认密码并启用 HTTPS。`config.yaml` 里包含 Passkey 公钥、会话签名密钥以及用户的其他配置，请勿公开。

## 应用更新（旧 Python 版）

在 Git 源码目录中使用 `uv run anycast` 启动，会由轻量管理进程托管服务。首次安装此功能后，请先手动停止旧服务，再用该命令启动一次。

设置页的「应用更新」跟随固定仓库 `Fatpandac/AnyCast` 的 `main` 分支，使用提交 SHA 标识版本，提交说明展示当前运行提交（不含）到最新 main 提交（含）之间的全部提交，包含 hash、时间和完整消息，最新在前。服务启动后及每小时检查一次，也可点击「检查更新」（一分钟内复用检查结果）。只有发现可快进的新提交时，才提供「更新并重启」，不会自动无人值守安装。安装前会再次核对确认过的 SHA；main 若又有新提交，需要重新检查确认。

一键安装仅支持 macOS/Linux、单 worker、可写且无未提交修改的 main 工作区，并需要 Git 和 uv。正在下载或扫描、分支分叉、本地领先或运行版本与工作树不同，都不会强制覆盖。更新时暂时禁止新下载和配置写入，保留 `config.yaml`、`database.db`、Cookie 文件及已下载音频；使用仓库已提交的前端构建产物，不要求部署机器安装 pnpm。

更新流程会先备份配置和 SQLite 数据库，再停止子进程、快进代码、运行 `uv sync --locked`、重启并核对 HTTP 就绪状态和运行 SHA。失败会尝试恢复旧提交及依赖；恢复失败时请查看服务器终端。管理进程自身的更新日志、状态和私有备份保存在以下目录，不对网页静态服务开放：

```bash
git rev-parse --git-path anycast-updates
# update.log：管理进程日志；state.json：阶段、原提交、目标提交及失败原因
# backups/<operation_id>/：config.yaml 和 database.db 的安装前备份
```

服务短暂断开时，设置页会自动重连并核对目标版本；重连超时不代表安装已经停止，请查看终端或手动检查状态，勿同时操作 Git 或重复启动应用。进程被异常终止后，下次受管启动会拒绝重放旧请求；对已开始的安装尝试安全恢复，遇到本地修改会停止并要求人工处理。

如需人工恢复，先停止管理进程，检查 `git status` 和私有 `state.json` 中的 `previous`、`target`。**不要对有本地修改的工作区执行强制 reset/clean**。确认当前 HEAD、原提交及备份后自行恢复代码，执行 `uv sync --locked`，再运行 `uv run anycast`；涉及数据恢复时先另行备份当前数据库。

管理进程在升级期间保持运行，因此更新协议须向后兼容；涉及管理进程自身逻辑的变更，需要手动重启一次 `uv run anycast` 才生效。缺少 Git、uv 或在不支持的系统上启动时，会回退到普通服务模式，并在更新区说明安装不可用。

自动回退不能保证修复网络或依赖安装故障，也不支持不可逆的数据库/配置迁移；main 上的后续变更须保持向后兼容。更新相当于授权可信 main 代码在本机执行，请保护管理员账号及仓库权限。Docker、Windows、多 worker 或非 Git 安装应由外部部署工具更新；直接运行 `uv run src/main.py` 仍可使用后台，但不能在页面安装更新。

## API

- `GET /health`：获取服务状态和播客数量
- `GET /podcasts`：获取所有配置中的播客
- `GET /podcasts/{name}`：获取单个播客信息和 RSS 链接
- `GET /rss/{name}`：订阅该播客 RSS
- `GET /media/{name}/{file_name}`：获取生成后的音频文件

例如 RSS 订阅：
`https://<host>:<port>/rss/anycast1`

## Neovim + Pyright

如果看到 `apscheduler` 的 `reportMissingImports`，先确认使用项目虚拟环境：

```bash
uv sync --group dev
uv run pyright src
```

项目已新增 `pyrightconfig.json`，会把解释器定位到本仓库 `.venv` 并把 `src` 作为源码搜索路径。修改完依赖或配置后，重启 Neovim 的 Pyright LSP 即可刷新。

## 类型检查 Hook

本项目已在 `pre-commit` 中加入提交前类型检查：

```bash
uv sync --group dev
pre-commit install
```

之后每次 `git commit` 会执行 `uv run --with pyright pyright src`，即在提交前进行 Python 类型检查。

## 运行（旧 Python 版）

需要 Python 3.11 或更新版本。YouTube 解析和下载调用外部 `yt-dlp`，不再安装项目内的 `yt-dlp` / `yt-dlp-ejs` Python 依赖。执行前会检查可执行文件及版本（最低 `2026.10.26`），日志记录实际路径和版本；缺失、版本无法识别或过旧会明确报错，不会回退到 Python 库。

macOS 可通过 Homebrew 安装 YouTube 所需工具（`ffmpeg` / `ffprobe` 用于提取音频）：

```bash
brew install yt-dlp ffmpeg node
# yt-dlp 可独立升级，无需更新项目或重启服务
brew upgrade yt-dlp
```

Linux 或其他系统请安装外部 `yt-dlp`、`ffmpeg`（含 `ffprobe`）和 Node.js，确保它们在服务的 `PATH` 中。外部 yt-dlp 的 EJS 组件及运行环境由它自己的安装方式管理，不由项目锁文件管理。若安装的是不包含 EJS 的官方可执行文件，请按 yt-dlp 官方文档配置 EJS。

RSS 会为 YouTube 的 WebP 封面提供 JPG 链接。首次访问封面时，服务用 `ffmpeg` 转换并保存到 `downloads/.artwork/`；后续直接使用缓存，不改原始封面记录。

可在 `config.yaml` 的现有 `youtube` 节点添加：

```yaml
youtube:
  executable: yt-dlp  # 默认从 PATH 查找；建议多环境部署时明确指定外部命令的绝对路径
  auto_update: false
  # cookies_file: /path/to/cookies.txt
```

`auto_update: true` 会在首次使用及之后最多每 24 小时调用一次官方 `yt-dlp --update`（仅当前进程内无 yt-dlp 任务时尝试；重启后重新计时），然后重新检查版本。升级失败会记录警告：当前版本仍兼容时继续，否则停止本次操作。默认关闭，不会自动提权或运行任意升级脚本。**Homebrew、pip 等包管理器安装通常不支持官方自更新**，请使用安装时的工具升级，例如 `brew upgrade yt-dlp`；要使用应用内自动升级，请使用支持 `--update` 且当前用户有写权限的官方独立可执行文件。配置只在 YAML 中提供，后台保存 Cookie 设置会保留这些字段。

自动升级失败还会在已登录的 admin 页面内容区顶部显示紧凑状态卡；点击「查看详情」可查看官方错误和手动升级建议，页面每 30 秒刷新状态。普通下载成功不会清除升级失败提醒；下一次自动升级成功后清除。提醒只保存在当前服务进程内，重启后清空，历史详情仍可查运行日志。读取状态失败会明确提示，且不会覆盖已知的升级失败原因。

迁移后首次执行 `uv sync --locked` 会清理旧虚拟环境中的 yt-dlp，因此请先安装好外部版本，避免 PATH 仍指向即将移除的 `.venv/bin/yt-dlp`。项目更新不会升级或降级外部 yt-dlp，项目回退也不会回退它。

播客级 `yt_dlp_options` 仍使用常用 Python API 风格键名，包括 `extractor_args`、`proxy`、`format`、`cookiefile`、`cookiesfrombrowser`、`http_headers`、`js_runtimes`、重试/超时/限速参数，以及 `FFmpegExtractAudio` 后处理。未知参数或不支持的参数类型会报错，不再承诺支持所有 Python API 选项。Cookie 文件仍为每个任务复制隔离；下载错误或缺失分片不会作为成功写入数据库。

```bash
uv sync --group dev
uv run anycast
```

如果只需要运行测试：

```bash
uv run pytest --cov=src --cov-report=html --cov-fail-under=90
```
