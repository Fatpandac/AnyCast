# -*- coding: utf-8 -*-
from __future__ import annotations

import mimetypes
import logging
from logging.handlers import RotatingFileHandler
import asyncio
import os
import secrets
from contextlib import asynccontextmanager
from datetime import datetime, timezone
from subprocess import SubprocessError
from urllib.parse import quote
from pathlib import Path

from pydantic import BaseModel, Field, field_validator
from fastapi.security import HTTPBasicCredentials
from typing import Annotated
from fastapi import Depends, FastAPI, Query
from fastapi import HTTPException
from fastapi import Request
from fastapi.responses import FileResponse, Response, RedirectResponse
from fastapi.staticfiles import StaticFiles
from fastapi.middleware.cors import CORSMiddleware
from starlette.concurrency import run_in_threadpool
from feedgen.feed import FeedGenerator
from httpx import HTTPError as HTTPClientError
from src.admin import (
    CookieFilePayload,
    browser_origin,
    PasswordPayload,
    PodcastPayload,
    SettingsPayload,
    check_admin_request_origin,
    hash_admin_password,
    require_admin,
    uses_default_admin_password,
    verify_admin_password,
    _security,
)
from src.config import (
    add_podcast,
    check_config_file,
    get_admin_settings,
    get_admin_cookie_file,
    get_admin_password_hash,
    get_passkey_config,
    get_public_origin,
    normalize_public_origin,
    update_passkey_origin,
    get_config,
    remove_podcast,
    update_admin_cookie_file,
    update_admin_password_hash,
    update_admin_settings,
    update_podcast,
)
from src import artwork, downloader, inbox, passkeys, ytdlp
from src.updates import UpdateError, UpdateService, write_json
from src.database import (
    count_episodes_by_podcast,
    get_episodes,
    get_podcast,
    get_podcast_by_episode,
    init_database,
)
from src.downloader import run_downloader, request_stop, request_stop_reset
from src.jobs import start_cron_jobs, stop_cron_jobs, sync_cron_jobs


class PrivateRotatingFileHandler(RotatingFileHandler):
    def _open(self):
        stream = super()._open()
        os.chmod(self.baseFilename, 0o600)
        return stream


log = logging.getLogger(__name__)
_manual_updates: dict[str, asyncio.Task[None]] = {}
update_service = UpdateService()
_service_ready = False


def resume_update_gate() -> bool:
    if downloader.downloads_paused() and not update_service.busy():
        downloader.resume_after_update()
        return True
    return False


async def _check_updates_periodically() -> None:
    while True:
        if downloader.downloads_paused():
            await asyncio.sleep(0.5)
            continue
        try:
            # 与耗时下载使用的 asyncio 默认线程池隔离。
            await run_in_threadpool(update_service.check)
        except UpdateError as exc:
            log.warning("检查应用更新失败：%s", exc)
        await asyncio.sleep(3600)


def _update_finished(name: str, task: asyncio.Task[None]) -> None:
    _manual_updates.pop(name, None)
    if not task.cancelled():
        try:
            task.result()
            log.info("手动更新结束：%s", name)
        except Exception:
            log.exception("手动更新失败：%s", name)


RUNTIME_LOG_PATH = Path("logs/anycast-runtime.log")
LOG_BACKUPS = 5


def start_runtime_log() -> RotatingFileHandler:
    # shortcut: file rotation assumes one writer; use a shared log service with multiple workers.
    RUNTIME_LOG_PATH.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    handler = PrivateRotatingFileHandler(
        RUNTIME_LOG_PATH,
        maxBytes=10 * 1024 * 1024,
        backupCount=LOG_BACKUPS,
        encoding="utf-8",
    )
    handler.setLevel(logging.INFO)
    handler.setFormatter(
        logging.Formatter("%(asctime)s %(levelname)s %(name)s: %(message)s")
    )
    logging.getLogger().setLevel(logging.INFO)
    logging.getLogger().addHandler(handler)
    return handler


@asynccontextmanager
async def lifespan(_app: FastAPI):
    global _service_ready
    _service_ready = False
    check_config_file()
    init_database()
    request_stop_reset()
    downloader.resume_after_update()
    config = get_config()
    runtime_handler = start_runtime_log()
    download_tasks: list[asyncio.Task] = []
    started = False
    verifying = bool(update_service.token) and os.getenv("ANYCAST_UPDATE_VERIFY") == "1"
    if verifying:
        downloader.pause_for_update()

    def start_downloads() -> None:
        nonlocal started
        started = True
        download_tasks.extend(
            asyncio.create_task(run_downloader(podcast))
            for podcast in config["podcasts"]
        )
        download_tasks.append(asyncio.create_task(inbox.run_worker()))
        start_cron_jobs()

    async def maintain_gate() -> None:
        while True:
            if resume_update_gate():
                log.info(
                    "应用更新状态：%s",
                    update_service.operation().get("message", "已解除更新锁定"),
                )
                if not started:
                    start_downloads()
            await asyncio.sleep(0.5)

    if not verifying:
        start_downloads()
    background = [
        asyncio.create_task(_check_updates_periodically()),
        asyncio.create_task(maintain_gate()),
    ]
    try:
        _service_ready = True
        if update_service.managed():
            server = config.get("server", {})
            host = server.get("host", "0.0.0.0")
            host = (
                "127.0.0.1"
                if host in ("0.0.0.0", "localhost")
                else "::1" if host == "::" else host
            )
            host = f"[{host}]" if ":" in host else host
            write_json(
                update_service.repo.state_dir / "ready.json",
                {
                    "token": update_service.token,
                    "sha": update_service.running_sha,
                    "url": f"http://{host}:{server.get('port', 8000)}/_internal/update-health",
                },
            )
        yield
    finally:
        _service_ready = False
        request_stop()
        tasks = [*background, *download_tasks, *_manual_updates.values()]
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
        _manual_updates.clear()
        stop_cron_jobs()
        downloader.resume_after_update()
        logging.getLogger().removeHandler(runtime_handler)
        runtime_handler.close()


app = FastAPI(
    title="AnyCast",
    debug=os.getenv("DEBUG", "").lower() in ("1", "true", "yes"),
    lifespan=lifespan,
)
app.include_router(inbox.router)
app.add_middleware(
    CORSMiddleware,
    allow_origins=["*"],
    allow_credentials=False,
    allow_methods=["*"],
    allow_headers=["*"],
)

_admin_static_dir = Path(__file__).resolve().parent / "admin_static"
_admin_index = _admin_static_dir / "index.html"
app.mount(
    "/assets",
    StaticFiles(directory=_admin_static_dir / "assets", check_dir=False),
    name="admin-assets",
)


@app.get("/health")
async def health():
    podcasts = _get_podcasts_from_file()
    return {"status": "ok", "podcast_count": len(podcasts)}


def _runtime_log_page(before: str | None, after: str | None = None) -> dict:
    paths = [
        RUNTIME_LOG_PATH,
        *(Path(f"{RUNTIME_LOG_PATH}.{i}") for i in range(1, LOG_BACKUPS + 1)),
    ]
    files = [
        (path, path.stat()) for path in paths if path.is_file() and path.stat().st_size
    ]
    if not files:
        return {"lines": [], "before": None, "after": None}
    if after:
        inode, position = map(int, after.split(":"))
        index = next(
            (i for i, (_, stat) in enumerate(files) if stat.st_ino == inode), None
        )
        if index is None or position > files[index][1].st_size:
            raise HTTPException(status_code=409, detail="日志已轮转，正在加载最新记录")
        lines: list[bytes] = []
        cursor = after
        for path, stat in reversed(files[: index + 1]):
            with path.open("rb") as stream:
                stream.seek(position if stat.st_ino == inode else 0)
                while stream.tell() < stat.st_size and len(lines) < 100:
                    line = stream.readline(stat.st_size - stream.tell())
                    if not line.endswith(b"\n"):
                        break
                    lines.append(line)
                    cursor = f"{stat.st_ino}:{stream.tell()}"
            if len(lines) == 100:
                break
        return {
            "lines": [
                line.decode("utf-8", errors="replace").rstrip("\r\n") for line in lines
            ],
            "before": None,
            "after": cursor,
        }
    if before:
        inode, position = map(int, before.split(":"))
        index = next(
            (i for i, (_, stat) in enumerate(files) if stat.st_ino == inode), None
        )
        if index is None or position > files[index][1].st_size:
            raise HTTPException(
                status_code=409, detail="更早的日志已轮转，无法继续加载"
            )
    else:
        index, position = 0, files[0][1].st_size

    lines: list[bytes] = []
    cursor = None
    while index < len(files) and len(lines) < 100:
        path, stat = files[index]
        with path.open("rb") as stream:
            data = b""
            offset = position
            while offset > 0 and data.count(b"\n") <= 100 - len(lines):
                count = min(offset, 8192)
                offset -= count
                stream.seek(offset)
                data = stream.read(count) + data
            entries = data.splitlines(keepends=True)
            if offset > 0:
                entries = entries[1:]  # first fragment may start mid-line
            selected = entries[-(100 - len(lines)) :]
            start = position - sum(map(len, selected))
            lines = selected + lines
        index += 1
        cursor = (
            f"{stat.st_ino}:{start}"
            if start > 0
            else (
                f"{files[index][1].st_ino}:{files[index][1].st_size}"
                if index < len(files)
                else None
            )
        )
        position = files[index][1].st_size if index < len(files) else 0
    return {
        "lines": [
            line.decode("utf-8", errors="replace").rstrip("\r\n") for line in lines
        ],
        "before": cursor,
        "after": f"{files[0][1].st_ino}:{files[0][1].st_size}",
    }


@app.get("/api/admin/logs")
async def admin_logs(
    response: Response,
    before: Annotated[
        str | None, Query(max_length=50, pattern=r"^[0-9]+:[0-9]+$")
    ] = None,
    after: Annotated[
        str | None, Query(max_length=50, pattern=r"^[0-9]+:[0-9]+$")
    ] = None,
    _auth: None = Depends(require_admin),
):
    if before and after:
        raise HTTPException(status_code=422, detail="只能指定 before 或 after")
    response.headers["Cache-Control"] = "no-store"
    return _runtime_log_page(before, after)


class InstallUpdatePayload(BaseModel):
    target: str = Field(pattern=r"^[0-9a-f]{40}$")


@app.get("/_internal/update-health", include_in_schema=False)
async def update_health(request: Request):
    if (
        not update_service.token
        or not update_service.managed()
        or not secrets.compare_digest(
            request.headers.get("X-AnyCast-Supervisor", "").encode(),
            update_service.token.encode(),
        )
    ):
        raise HTTPException(status_code=404, detail="Not Found")
    return {"sha": update_service.running_sha, "ready": _service_ready}


def _update_status(status: dict) -> dict:
    if downloader.active_downloads():
        return {
            **status,
            "can_update": False,
            "reason": "正在下载或扫描，请完成后再更新",
        }
    return status


@app.get("/api/admin/updates")
async def admin_update_status(response: Response, _auth: None = Depends(require_admin)):
    response.headers["Cache-Control"] = "no-store"
    try:
        return _update_status(await run_in_threadpool(update_service.status))
    except UpdateError as exc:
        raise HTTPException(503, str(exc)) from exc


@app.post("/api/admin/updates/check")
async def admin_check_update(
    request: Request, response: Response, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request, allow_during_update=True)
    response.headers["Cache-Control"] = "no-store"
    try:
        return _update_status(await run_in_threadpool(update_service.check))
    except UpdateError as exc:
        raise HTTPException(503, str(exc)) from exc


@app.post("/api/admin/updates/install", status_code=202)
async def admin_install_update(
    payload: InstallUpdatePayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request, allow_during_update=True)
    if downloader.downloads_paused():
        raise HTTPException(409, "应用更新中，请勿重复提交")
    if not downloader.pause_for_update():
        raise HTTPException(409, "正在下载或扫描，请完成后再更新")
    try:
        return update_service.queue(payload.target)
    except UpdateError as exc:
        downloader.resume_after_update()
        raise HTTPException(409, str(exc)) from exc
    except BaseException:
        if not update_service.requested:
            downloader.resume_after_update()
        raise


@app.get("/api/admin/ytdlp")
async def admin_ytdlp_status(response: Response, _auth: None = Depends(require_admin)):
    response.headers["Cache-Control"] = "no-store"
    return {"update_error": ytdlp.get_update_error()}


@app.get("/api/admin/settings")
async def admin_settings(_auth: None = Depends(require_admin)):
    return get_admin_settings()


@app.put("/api/admin/settings")
async def admin_save_settings(
    payload: SettingsPayload, request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    update_admin_settings(
        {"host": payload.server.host, "port": payload.server.port},
        {
            "cookies_file": payload.youtube.cookies_file,
            "cookies_from_browser": payload.youtube.cookies_from_browser,
        },
    )
    return get_admin_settings()


@app.put("/api/admin/settings/password")
async def admin_change_password(
    payload: PasswordPayload, request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    previous_hash = get_admin_password_hash()
    if not verify_admin_password(payload.current_password):
        raise HTTPException(status_code=403, detail="当前密码错误")
    if (
        payload.new_password == payload.current_password
        or payload.new_password == "adminadmin"
    ):
        raise HTTPException(
            status_code=422, detail="新密码不能与当前密码或默认密码相同"
        )
    try:
        update_admin_password_hash(
            previous_hash, hash_admin_password(payload.new_password)
        )
    except ValueError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    return {"status": "updated"}


@app.get("/api/admin/settings/cookies")
async def admin_cookie_file(
    request: Request, response: Response, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    response.headers["Cache-Control"] = "no-store"
    try:
        return get_admin_cookie_file()
    except FileNotFoundError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc
    except (ValueError, UnicodeError) as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@app.put("/api/admin/settings/cookies")
async def admin_save_cookie_file(
    payload: CookieFilePayload, request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    try:
        revision = update_admin_cookie_file(
            payload.path, payload.content, payload.revision
        )
    except FileNotFoundError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc
    except ValueError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    return {"revision": revision}


@app.get("/api/admin/podcasts")
async def admin_podcasts(_auth: None = Depends(require_admin)):
    podcasts = [
        {**podcast, "episode_count": count_episodes_by_podcast(podcast["name"])}
        for podcast in _get_podcasts_from_file()
    ]
    return {
        "podcasts": podcasts,
        "uses_default_password": uses_default_admin_password(),
    }


@app.post("/api/admin/podcasts", status_code=201)
async def admin_add_podcast(
    payload: PodcastPayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    podcast = payload.to_podcast()
    try:
        add_podcast(podcast)
    except ValueError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    init_database()
    sync_cron_jobs()
    return {"podcast": podcast}


@app.put("/api/admin/podcasts/{name}")
async def admin_update_podcast(
    name: str,
    payload: PodcastPayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    if payload.name != name:
        raise HTTPException(status_code=400, detail="不能修改播客名称")
    podcast = payload.to_podcast()
    try:
        update_podcast(name, podcast)
    except ValueError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc
    init_database()
    sync_cron_jobs()
    return {"podcast": podcast}


@app.post("/api/admin/podcasts/{name}/update", status_code=202)
async def admin_run_podcast_update(
    name: str, request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    podcast = next(
        (item for item in _get_podcasts_from_file() if item["name"] == name), None
    )
    if podcast is None:
        raise HTTPException(status_code=404, detail="播客不存在")
    if name in _manual_updates:
        raise HTTPException(status_code=409, detail="更新任务已提交")
    task = asyncio.create_task(run_downloader(podcast))
    _manual_updates[name] = task
    task.add_done_callback(lambda done: _update_finished(name, done))
    log.info("手动更新已提交：%s", name)
    return {"status": "queued"}


@app.get("/api/admin/podcasts/{name}")
async def admin_podcast_detail(name: str, _auth: None = Depends(require_admin)):
    podcast = next(
        (item for item in _get_podcasts_from_file() if item["name"] == name), None
    )
    if not podcast:
        raise HTTPException(status_code=404, detail=f"Podcast {name} not found")
    episodes = get_episodes(name, sort_by="date", sort_order="desc")
    return {"podcast": podcast, "episodes": episodes}


@app.delete("/api/admin/podcasts/{name}")
async def admin_remove_podcast(
    name: str, request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    try:
        remove_podcast(name)
    except ValueError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc
    sync_cron_jobs()
    return {"status": "removed"}


class PasskeyOriginPayload(BaseModel):
    origin: str = Field(max_length=320)
    confirm_change: bool = False

    @field_validator("origin")
    @classmethod
    def validate_origin(cls, value: str) -> str:
        return normalize_public_origin(value)


class PasskeyCredentialPayload(BaseModel):
    challenge: str = Field(min_length=32, max_length=256)
    credential: dict


@app.get("/api/public-origin", include_in_schema=False)
async def public_origin_settings(response: Response):
    response.headers["Cache-Control"] = "no-store"
    return {"public_origin": get_public_origin()}


@app.put("/api/admin/settings/public-origin")
async def admin_public_origin(
    payload: PasskeyOriginPayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    if (
        request.headers.get("origin") != browser_origin(request)
        or request.headers.get("x-anycast-admin") != "public-origin"
    ):
        raise HTTPException(403, "请在已登录的 AnyCast 后台绑定域名")
    try:
        update_passkey_origin(payload.origin, confirm_change=payload.confirm_change)
    except ValueError as exc:
        raise HTTPException(409, str(exc)) from exc
    return get_admin_settings()["admin"]


@app.put("/api/admin/settings/passkey-origin")
async def admin_passkey_origin(
    payload: PasskeyOriginPayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    update_passkey_origin(payload.origin)
    return get_admin_settings()["admin"]


def _require_strong_password() -> None:
    if uses_default_admin_password():
        raise HTTPException(403, "请先修改默认管理员密码，再注册 Passkey")


@app.post("/api/admin/passkeys/register/options")
async def admin_passkey_registration_options(
    request: Request, _auth: None = Depends(require_admin)
):
    check_admin_request_origin(request)
    _require_strong_password()
    return passkeys.registration_options(request)


@app.post("/api/admin/passkeys/register/verify")
async def admin_passkey_registration(
    payload: PasskeyCredentialPayload,
    request: Request,
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    _require_strong_password()
    passkeys.register(request, payload.challenge, payload.credential)
    return get_admin_settings()["admin"]


@app.post("/api/admin/passkeys/login/options")
async def admin_passkey_auth_options(request: Request):
    check_admin_request_origin(request)
    return passkeys.authentication_options(request)


@app.post("/api/admin/passkeys/login/verify")
async def admin_passkey_auth(
    payload: PasskeyCredentialPayload, request: Request, response: Response
):
    check_admin_request_origin(request)
    session = passkeys.authenticate(request, payload.challenge, payload.credential)
    response.set_cookie(
        passkeys.COOKIE,
        session,
        max_age=12 * 3600,
        secure=True,
        httponly=True,
        samesite="lax",
    )
    response.headers["Cache-Control"] = "no-store"
    return {"status": "ok"}


@app.get("/basic", include_in_schema=False)
async def admin_basic(
    request: Request,
    credentials: Annotated[HTTPBasicCredentials | None, Depends(_security)],
):
    try:
        require_admin(request, credentials)
    except HTTPException as exc:
        if exc.status_code == 401:
            raise HTTPException(
                401, "请使用管理员密码登录", headers={"WWW-Authenticate": "Basic"}
            ) from exc
        raise
    destination = "/inbox" if request.query_params.get("next") == "inbox" else "/"
    return RedirectResponse(destination, status_code=303)


@app.get("/", include_in_schema=False)
@app.get("/login", include_in_schema=False)
@app.get("/settings", include_in_schema=False)
@app.get("/inbox", include_in_schema=False)
@app.get("/podcast/{name}", include_in_schema=False)
async def admin_spa(
    request: Request,
    credentials: Annotated[HTTPBasicCredentials | None, Depends(_security)],
):
    if request.url.path != "/login":
        try:
            require_admin(request, credentials)
        except HTTPException as exc:
            if exc.status_code != 401 or not get_passkey_config().get("passkeys"):
                raise
            suffix = "?next=inbox" if request.url.path == "/inbox" else ""
            return RedirectResponse("/login" + suffix, status_code=303)
    if not _admin_index.exists():
        raise HTTPException(
            status_code=503,
            detail="管理前端尚未构建，请运行 pnpm install && pnpm build",
        )
    return FileResponse(_admin_index)


def _get_podcasts_from_file():
    return get_config()["podcasts"]


def podcast_exists(name: str):
    return name in list(map(lambda podcast: podcast["name"], _get_podcasts_from_file()))


_CHANNEL_ARTWORK = "~"


def _rss_artwork_url(
    request: Request, name: str, source: str | None, episode_id: str = _CHANNEL_ARTWORK
) -> str | None:
    if source and source.endswith((".jpg", ".png")):
        return source
    if key := artwork.youtube_webp_key(source):
        return str(
            request.url_for(
                "podcast_artwork", name=name, episode_id=episode_id, key=key
            )
        )
    return None


def _build_rss(
    channel_title: str,
    channel_link: str,
    channel_rss_url: str,
    channel_description: str,
    channel_image: str | None,
    episodes: list[dict],
    name: str,
    request: Request,
) -> bytes:
    _BRANDING = "由 AnyCast 生成 · https://github.com/Fatpandac/AnyCast"
    fg = FeedGenerator()
    fg.load_extension("podcast")
    fg.id(channel_rss_url)
    fg.title(channel_title)
    fg.link(href=channel_link)
    fg.description(channel_description)
    cover = _rss_artwork_url(request, name, channel_image)
    if not cover and episodes:
        latest = episodes[0]
        cover = _rss_artwork_url(
            request, name, latest.get("cover_image_url"), latest["episode_id"]
        )
    if cover:
        fg.podcast.itunes_image(cover)  # type: ignore[attr-defined]
        fg.image(url=cover, title=channel_title, link=channel_link)

    for ep in episodes:
        encoded_name = quote(ep["file_name"])
        ep_url = str(
            request.url_for("podcast_media", name=name, file_name=encoded_name)
        )
        media_type, _ = mimetypes.guess_type(ep["file_name"])
        media_file = Path("downloads") / name / ep["file_name"]
        file_size = media_file.stat().st_size if media_file.exists() else 0

        fe = fg.add_entry()
        fe.id(ep["episode_id"])
        fe.title(ep["title"] or ep["file_name"])
        fe.link(href=ep_url)
        fe.enclosure(ep_url, file_size, media_type or "audio/mpeg")
        desc = ep.get("description") or ""
        fe.description(f"{desc}\n\n{_BRANDING}" if desc else _BRANDING)
        if cover := _rss_artwork_url(
            request, name, ep.get("cover_image_url"), ep["episode_id"]
        ):
            fe.podcast.itunes_image(cover)  # type: ignore[attr-defined]

        raw_pub = ep.get("published_at") or ep.get("created_at")
        if raw_pub:
            try:
                pub_dt = datetime.fromisoformat(str(raw_pub))
            except ValueError:
                pub_dt = datetime.strptime(str(raw_pub), "%Y-%m-%d %H:%M:%S")
            if pub_dt.tzinfo is None:
                pub_dt = pub_dt.replace(tzinfo=timezone.utc)
            fe.published(pub_dt)

    return fg.rss_str(pretty=True)


@app.get("/podcasts")
async def podcasts():
    return {"podcasts": _get_podcasts_from_file()}


@app.get("/podcasts/{name}", name="podcast_info")
async def podcasts_with_name(name: str, request: Request):
    if podcast_exists(name):
        config = list(filter(lambda it: it["name"] == name, _get_podcasts_from_file()))[
            0
        ]
        return {
            "name": name,
            "rss": str(request.url_for("podcast_rss", name=name)),
            "config": config,
        }
    else:
        raise HTTPException(status_code=404, detail=f"Podcast {name} not found")


@app.get("/media/{name}/{file_name}")
async def podcast_media(name: str, file_name: str):
    media_dir = Path("downloads") / name
    media_file = media_dir / Path(file_name).name
    if not media_file.exists():
        raise HTTPException(status_code=404, detail="media not found")
    media_type, _ = mimetypes.guess_type(media_file.name)
    return FileResponse(media_file, media_type=media_type or "application/octet-stream")


@app.head("/artwork/{name}/{episode_id}/{key}.jpg", include_in_schema=False)
@app.get("/artwork/{name}/{episode_id}/{key}.jpg")
def podcast_artwork(name: str, episode_id: str, key: str):
    if not podcast_exists(name):
        raise HTTPException(status_code=404, detail="Podcast not found")
    if episode_id == _CHANNEL_ARTWORK:
        source = (get_podcast(name) or {}).get("channel_image")
    else:
        source = (get_podcast_by_episode(name, episode_id) or {}).get("cover_image_url")
    if not source or artwork.youtube_webp_key(source) != key:
        raise HTTPException(status_code=404, detail="Artwork not found")
    try:
        path = artwork.get_youtube_jpg(source)
    except (HTTPClientError, OSError, SubprocessError, ValueError) as exc:
        log.warning("无法转换封面：%s / %s: %s", name, episode_id, exc)
        raise HTTPException(status_code=502, detail="Artwork unavailable") from exc
    return FileResponse(path, media_type="image/jpeg")


@app.get("/rss/{name}", name="podcast_rss")
async def podcast_rss(name: str, request: Request):
    if not podcast_exists(name):
        raise HTTPException(status_code=404, detail=f"Podcast {name} not found")

    config = list(filter(lambda it: it["name"] == name, _get_podcasts_from_file()))[0]
    podcast_row = get_podcast(name) or {}
    channel_title: str = podcast_row.get("channel_title") or config["name"]
    channel_description: str = (
        podcast_row.get("channel_description")
        or "由 AnyCast 生成 · https://github.com/Fatpandac/AnyCast"
    )
    channel_image: str | None = podcast_row.get("channel_image") or None

    episodes = get_episodes(
        name,
        limit=config["keep_latest"],
        sort_by="date",
        sort_order="desc",
    )
    rss_bytes = _build_rss(
        channel_title=channel_title,
        channel_link=str(request.url_for("podcast_info", name=name)),
        channel_rss_url=str(request.url_for("podcast_rss", name=name)),
        channel_description=channel_description,
        channel_image=channel_image,
        episodes=episodes,
        name=name,
        request=request,
    )
    return Response(content=rss_bytes, media_type="application/rss+xml; charset=utf-8")


def main():
    import uvicorn

    config = get_config()
    server = config.get("server", {})
    host = server.get("host", "0.0.0.0")
    port = server.get("port", 8000)
    uvicorn.run(
        app, host=host, port=port, log_level="debug", timeout_graceful_shutdown=2
    )


if __name__ == "__main__":
    main()
