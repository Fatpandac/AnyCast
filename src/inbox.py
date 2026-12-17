# -*- coding: utf-8 -*-
"""Persistent single-video inbox, independent of named playlist subscriptions."""
from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import os
import re
import secrets
from contextlib import closing
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from fastapi import APIRouter, Depends, HTTPException, Query, Request, Response
from fastapi.responses import FileResponse, JSONResponse, RedirectResponse
from feedgen.feed import FeedGenerator

from src import database, downloader, ytdlp
from src.admin import browser_origin, check_admin_request_origin, require_admin
from src.config import get_public_origin

log = logging.getLogger(__name__)
router = APIRouter()
MEDIA_DIR = Path("inbox-media")
NO_STORE = {"Cache-Control": "no-store", "Referrer-Policy": "no-referrer"}
SUMMARY = "id, source_url, status, title, created_at, attempt, failure_code"
YOUTUBE_ID = r"[A-Za-z0-9_-]{11}"
BILI_ID = r"(?:BV[0-9A-Za-z]{10}|av[1-9][0-9]{0,17})"


def canonical_video(url: str) -> tuple[str, str]:
    """Parse allowlisted URL forms only. Never pass the original URL to a downloader."""
    try:
        parsed = urlsplit(url.strip())
        host = parsed.netloc.lower()
        path = parsed.path.rstrip("/")
        query = parse_qs(parsed.query, keep_blank_values=True, max_num_fields=64)
        if parsed.scheme not in {"https", "http"}:
            raise ValueError
        if host in downloader.YOUTUBE_HOSTS:
            video_id = ""
            if host == "youtu.be":
                video_id = path.removeprefix("/")
            elif path == "/watch" and len(query.get("v", [])) == 1:
                video_id = query["v"][0]
            elif match := re.fullmatch(
                r"/(?:shorts|live|embed)/(" + YOUTUBE_ID + ")", path
            ):
                video_id = match[1]
            if re.fullmatch(YOUTUBE_ID, video_id):
                return "yt-" + video_id, "https://www.youtube.com/watch?v=" + video_id
        if host in {"www.bilibili.com", "bilibili.com", "m.bilibili.com"}:
            if match := re.fullmatch(r"/video/(" + BILI_ID + ")", path):
                parts = query.get("p", ["1"])
                if len(parts) == 1 and re.fullmatch(r"[1-9][0-9]{0,4}", parts[0]):
                    video_id, part = match[1], parts[0]
                    return (
                        f"bili-{video_id}-p{part}",
                        f"https://www.bilibili.com/video/{video_id}/?p={part}",
                    )
    except ValueError:
        pass
    raise HTTPException(422, "请输入 YouTube 或哔哩哔哩的单个视频页面地址")


def enqueue(url: str) -> dict:
    key, source = canonical_video(url)
    with closing(database.inbox_connection()) as db, db:
        db.execute(
            """INSERT INTO inbox_item (id, source_url) VALUES (?, ?)
               ON CONFLICT(id) DO UPDATE SET status='queued', failure_code='' WHERE status='failed'""",
            (key, source),
        )
        return dict(
            db.execute(
                f"SELECT {SUMMARY} FROM inbox_item WHERE id=?", (key,)
            ).fetchone()
        )


def _claim() -> dict | None:
    with closing(database.inbox_connection()) as db, db:
        item = db.execute(
            """UPDATE inbox_item SET status='downloading', attempt=attempt+1, failure_code=''
               WHERE id=(SELECT id FROM inbox_item WHERE status='queued' ORDER BY rowid LIMIT 1)
                 AND status='queued'
               RETURNING id, source_url, attempt"""
        ).fetchone()
        return dict(item) if item else None


def _failure_code(error: Exception) -> str:
    if isinstance(error, ytdlp.DownloadCommandError) and error.http_status == 403:
        return (
            "youtube_cookie_expired" if error.cookies_expired else "youtube_forbidden"
        )
    return "download_failed"


async def process_next() -> bool:
    with downloader.inbox_download_slot() as available:
        if not available or not (item := _claim()):
            return False
        key, attempt = item["id"], item["attempt"]
        try:
            MEDIA_DIR.mkdir(exist_ok=True)
            title, description = await downloader.download_inbox_audio(
                item["source_url"], key, MEDIA_DIR
            )
        except Exception as exc:
            log.exception("收件箱视频下载失败：%s（第 %s 次）", key, attempt)
            with closing(database.inbox_connection()) as db, db:
                db.execute(
                    """UPDATE inbox_item SET status='failed', failure_code=?
                       WHERE id=? AND status='downloading' AND attempt=?""",
                    (_failure_code(exc), key, attempt),
                )
        else:
            with closing(database.inbox_connection()) as db, db:
                db.execute(
                    """UPDATE inbox_item SET status='ready', title=?, description=?,
                       published_at=CURRENT_TIMESTAMP, failure_code=''
                       WHERE id=? AND status='downloading' AND attempt=?""",
                    (title, description, key, attempt),
                )
        return True


async def run_worker() -> None:
    # A single application process owns downloads (same assumption as the playlist scheduler).
    with closing(database.inbox_connection()) as db, db:
        db.execute("UPDATE inbox_item SET status='queued' WHERE status='downloading'")
    while True:
        try:
            if await process_next():
                continue
        except Exception:
            log.exception("收件箱队列暂不可用")
        await asyncio.sleep(2)


@router.get("/api/admin/inbox")
def admin_status(_auth: None = Depends(require_admin)):
    with closing(database.inbox_connection()) as db:
        return {
            "items": [
                dict(row)
                for row in db.execute(
                    f"SELECT {SUMMARY} FROM inbox_item ORDER BY rowid DESC LIMIT 100"
                )
            ]
        }


@router.post("/api/admin/inbox", status_code=202)
async def admin_add(
    request: Request,
    url: str = Query(max_length=2048),
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    return enqueue(url)


@router.post("/api/admin/inbox/{key}/retry", status_code=202)
async def admin_retry(
    key: str,
    request: Request,
    attempt: int = Query(ge=0, le=2**63 - 1),
    _auth: None = Depends(require_admin),
):
    check_admin_request_origin(request)
    with closing(database.inbox_connection()) as db, db:
        # A delayed retry for attempt N must never requeue a newer failure.
        db.execute(
            """UPDATE inbox_item SET status='queued', failure_code=''
               WHERE id=? AND status='failed' AND attempt=?""",
            (key, attempt),
        )
        row = db.execute(
            f"SELECT {SUMMARY} FROM inbox_item WHERE id=?", (key,)
        ).fetchone()
        if row is None:
            raise HTTPException(404, "收件箱任务不存在")
        return dict(row)


def _legacy_token() -> str:
    value = os.getenv("ANYCAST_INBOX_TOKEN", "")
    return value if len(value) >= 32 else ""


def _managed_token_matches(raw: str) -> bool:
    match = re.fullmatch(r"ac1_([0-9a-f]{24})_[A-Za-z0-9_-]{43}", raw)
    if not match:
        return False
    with closing(database.inbox_connection()) as db:
        row = db.execute(
            "SELECT digest FROM inbox_token WHERE id=?", (match[1],)
        ).fetchone()
    digest = hashlib.sha256(raw.encode()).hexdigest()
    valid = secrets.compare_digest(digest, row["digest"] if row else "0" * 64)
    return row is not None and valid


def _check_token_mutation(request: Request, *, pairing: bool = False) -> None:
    check_admin_request_origin(request)
    bound = get_public_origin()
    expected = browser_origin(request, bound)
    if pairing and bound and expected != bound:
        raise HTTPException(403, "请在绑定域名的 AnyCast 后台安装并配对脚本")
    if (
        request.headers.get("origin") != expected
        or request.headers.get("x-anycast-admin") != "inbox-tokens"
    ):
        raise HTTPException(403, "请在已登录的 AnyCast 后台完成令牌管理")


@router.get("/api/admin/inbox/tokens")
def list_tokens(_auth: None = Depends(require_admin)):
    with closing(database.inbox_connection()) as db:
        items = [
            dict(row)
            for row in db.execute(
                "SELECT id, created_at FROM inbox_token ORDER BY created_at DESC, rowid DESC"
            )
        ]
    return JSONResponse(
        {"items": items, "legacy_env_enabled": bool(_legacy_token())}, headers=NO_STORE
    )


@router.post("/api/admin/inbox/tokens", status_code=201)
def create_token(request: Request, _auth: None = Depends(require_admin)):
    _check_token_mutation(request, pairing=True)
    key = secrets.token_hex(12)
    raw = f"ac1_{key}_{secrets.token_urlsafe(32)}"
    with closing(database.inbox_connection()) as db, db:
        row = db.execute(
            "INSERT INTO inbox_token (id, digest) VALUES (?, ?) RETURNING created_at",
            (key, hashlib.sha256(raw.encode()).hexdigest()),
        ).fetchone()
    return JSONResponse(
        {"id": key, "created_at": row["created_at"], "token": raw},
        status_code=201,
        headers=NO_STORE,
    )


@router.delete("/api/admin/inbox/tokens/{key}", status_code=204)
def revoke_token(key: str, request: Request, _auth: None = Depends(require_admin)):
    _check_token_mutation(request)
    with closing(database.inbox_connection()) as db, db:
        db.execute("DELETE FROM inbox_token WHERE id=?", (key,))
    return Response(status_code=204, headers=NO_STORE)


@router.post("/api/inbox/add", status_code=202)
async def quick_add(request: Request, url: str = Query(max_length=2048)):
    expected = _legacy_token()
    auth = request.headers.get("authorization", "")
    raw = auth.removeprefix("Bearer ") if auth.startswith("Bearer ") else ""
    legacy_ok = bool(expected) and secrets.compare_digest(
        raw.encode(), expected.encode()
    )
    if not legacy_ok and not _managed_token_matches(raw):
        raise HTTPException(
            401, "请配置并使用收件箱专用令牌", headers={"WWW-Authenticate": "Bearer"}
        )
    if downloader.downloads_paused():
        raise HTTPException(503, "应用更新中，请稍后再试")
    return enqueue(url)


@router.get("/inbox/anycast.user.js", include_in_schema=False)
def userscript():
    return FileResponse(
        Path(__file__).with_name("anycast.user.js"), media_type="text/javascript"
    )


@router.get("/inbox/install.user.js", include_in_schema=False)
def install_userscript(request: Request):
    # The script is site-specific but public, with no credentials or trust in a
    # supplied target URL. The same-origin admin page authorizes pairing later.
    bound = get_public_origin()
    expected = browser_origin(request, bound)
    if bound and expected != bound:
        return RedirectResponse(
            bound + "/admin/inbox", status_code=303, headers=NO_STORE
        )
    origin = urlsplit(expected)
    host = origin.hostname
    if (
        not host
        or not re.fullmatch(
            r"(?:[A-Za-z0-9][A-Za-z0-9.-]*|\[[A-Fa-f0-9:]+\])(?::[0-9]{1,5})?",
            origin.netloc,
        )
        or any(
            host.rstrip(".").lower() == n or host.rstrip(".").lower().endswith("." + n)
            for n in ("youtube.com", "youtu.be", "bilibili.com", "b23.tv")
        )
        or not (
            origin.scheme == "https"
            or (origin.scheme == "http" and host in {"localhost", "127.0.0.1", "::1"})
        )
    ):
        raise HTTPException(
            400, "请从 HTTPS 地址访问 AnyCast；本机可使用 http://127.0.0.1"
        )
    prefix = str(request.scope.get("root_path", "")).rstrip("/")
    if not re.fullmatch(r"(?:/[A-Za-z0-9_~-]+)*", prefix):
        raise HTTPException(400, "AnyCast 反向代理路径无效")
    base = {"origin": f"{origin.scheme}://{origin.netloc}", "prefix": prefix}
    pattern_host = f"[{host}]" if ":" in host else host
    script = Path(__file__).with_name("anycast.user.js").read_text(encoding="utf-8")
    metadata = (
        f"// @match        {origin.scheme}://{pattern_host}{prefix}/admin/inbox*\n"
        f"// @connect      {pattern_host}\n"
        "// @downloadURL  none\n"
    )
    script = script.replace("// @connect      *\n", metadata, 1).replace(
        "null /* install-profile */", json.dumps(base), 1
    )
    return Response(script, media_type="text/javascript", headers=NO_STORE)


def _xml_text(value: str) -> str:
    return re.sub(
        r"[^\u0009\u000A\u000D\u0020-\uD7FF\uE000-\uFFFD\U00010000-\U0010FFFF]",
        "",
        value,
    )


@router.get("/inbox/feed.xml")
def inbox_feed(request: Request):
    feed = FeedGenerator()
    feed.load_extension("podcast")
    bound = get_public_origin()

    def link(name: str, **params: str) -> str:
        url = request.url_for(name, **params)
        return bound + url.path if bound else str(url)

    feed.id(link("inbox_feed"))
    feed.title("AnyCast 视频收件箱")
    feed.description("从 YouTube 和哔哩哔哩收藏的音频")
    feed.link(href=link("inbox_feed"), rel="self")
    feed.link(href=bound + request.base_url.path if bound else str(request.base_url))
    with closing(database.inbox_connection()) as db:
        for row in db.execute(
            "SELECT * FROM inbox_item WHERE status='ready' ORDER BY published_at, rowid"
        ):
            path = MEDIA_DIR / (row["id"] + ".m4a")
            try:
                size = path.stat().st_size
            except FileNotFoundError:
                continue
            entry = feed.add_entry()
            entry.guid(row["id"], permalink=False)
            entry.title(_xml_text(row["title"]) or row["id"])
            entry.description(_xml_text(row["description"]) or row["source_url"])
            entry.link(href=row["source_url"])
            entry.enclosure(
                link("inbox_audio", key=row["id"]),
                str(size),
                "audio/mp4",
            )
            entry.published(
                datetime.fromisoformat(row["published_at"]).replace(tzinfo=timezone.utc)
            )
    return Response(feed.rss_str(pretty=True), media_type="application/rss+xml")


@router.head("/inbox/media/{key}.m4a", include_in_schema=False, name="inbox_audio_head")
@router.get("/inbox/media/{key}.m4a")
def inbox_audio(key: str):
    with closing(database.inbox_connection()) as db:
        if not db.execute(
            "SELECT 1 FROM inbox_item WHERE id=? AND status='ready'", (key,)
        ).fetchone():
            raise HTTPException(404, "节目不存在")
    path = MEDIA_DIR / (key + ".m4a")
    if not path.is_file():
        raise HTTPException(404, "音频不存在")
    return FileResponse(path, media_type="audio/mp4")
