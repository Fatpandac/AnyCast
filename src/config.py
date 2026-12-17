# -*- coding: utf-8 -*-
from typing import Literal, TypedDict
from apscheduler.executors.base import logging
from pathlib import Path
import hashlib
import os
import re
from urllib.parse import urlsplit
import tempfile
import threading
import yaml


class Podcast(TypedDict):
    name: str
    url: str
    update_period_cron: str
    keep_latest: int | None  # 不填则保留全部已下载剧集，仅首次抓取最新若干集
    sort_by: Literal["date", "title"]
    sort_order: Literal["asc", "desc"]
    page_size: int  # 每次从播放列表最新的一端取多少条参与筛选
    yt_dlp_options: dict  # 常用 Python API 风格参数，由适配器转换为外部命令参数


class ServerConfig(TypedDict, total=False):
    host: str
    port: int


class YouTubeConfig(TypedDict, total=False):
    executable: str
    auto_update: bool
    cookies_file: str
    cookies_from_browser: str


class Config(TypedDict):
    podcasts: list[Podcast]
    server: ServerConfig
    youtube: YouTubeConfig


log = logging.getLogger(__name__)

__configFile = "config.yaml"
_config_lock = threading.Lock()

# 每次从播放列表取多少条参与筛选。播放列表可能有上百条，而每条没缓存的都要
# 单独解析一次详情，所以默认只取最新的一段。
DEFAULT_PAGE_SIZE = 20


def __get_config_file() -> str:
    config_path = Path(__file__).resolve().parents[1] / __configFile
    if not config_path.exists():
        raise FileNotFoundError(
            "Missing config.yaml. 请先复制 config.yaml.example 为 config.yaml 并按需修改后重试。"
        )
    return str(config_path)


def __check_podcast_name_is_unique(podcasts: list[Podcast]):
    return set(podcast["name"] for podcast in podcasts).__len__() == len(podcasts)


def __apply_podcast_defaults(podcast: dict) -> Podcast:
    """补全可选字段：keep_latest 缺省为 None（不清理旧集），排序缺省按最新发布。"""
    keep_latest = podcast.get("keep_latest")
    return {
        **podcast,
        "keep_latest": int(keep_latest) if keep_latest is not None else None,
        "sort_by": podcast.get("sort_by") or "date",
        "sort_order": podcast.get("sort_order") or "desc",
        "page_size": int(podcast.get("page_size") or DEFAULT_PAGE_SIZE),
        "yt_dlp_options": podcast.get("yt_dlp_options") or {},
    }  # type: ignore[return-value]


def check_config_file():
    with open(__get_config_file(), "r", encoding="utf-8") as f:
        config = yaml.safe_load(f)
    if not __check_podcast_name_is_unique(config["podcasts"]):
        raise Exception("Podcast name must be unique")


def get_config() -> Config:
    with open(__get_config_file(), "r", encoding="utf-8") as f:
        config = yaml.safe_load(f)
    config["podcasts"] = [
        __apply_podcast_defaults(podcast) for podcast in config["podcasts"]
    ]
    return config


def _write_config(config: dict) -> None:
    path = Path(__get_config_file())
    fd, temporary = tempfile.mkstemp(dir=path.parent, prefix=f".{path.name}.")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            # shortcut: PyYAML 不保留手写注释；需要保留注释时再换 round-trip YAML 库。
            yaml.safe_dump(config, f, allow_unicode=True, sort_keys=False)
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def get_admin_password_hash() -> str | None:
    with open(__get_config_file(), "r", encoding="utf-8") as f:
        config = yaml.safe_load(f)
    return (config.get("admin") or {}).get("password_hash")


def update_admin_password_hash(previous_hash: str | None, password_hash: str) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        admin = config.get("admin") or {}
        if admin.get("password_hash") != previous_hash:
            raise ValueError("密码已被其他请求修改，请刷新后重试")
        config["admin"] = {**admin, "password_hash": password_hash}
        _write_config(config)


def normalize_public_origin(value: str) -> str:
    """Canonical HTTPS origin with a WebAuthn-compatible DNS hostname."""
    value = value.strip()
    if not value:
        return ""
    msg = "请输入完整的 HTTPS 域名（可选端口，不含路径、参数或账号）"
    match = re.fullmatch(
        r"https://([a-z0-9.-]{1,253})(?::([0-9]{1,5}))?/?", value, re.I | re.ASCII
    )
    if not match:
        raise ValueError(msg)
    host = match[1].lower()
    labels = host.split(".")
    if (
        len(labels) < 2
        or not labels[-1][:1].isalpha()
        or any(
            not re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label)
            for label in labels
        )
        or any(
            host == name or host.endswith("." + name)
            for name in ("youtube.com", "youtu.be", "bilibili.com", "b23.tv")
        )
    ):
        raise ValueError(msg)
    port = int(match[2]) if match[2] is not None else 443
    if not 1 <= port <= 65535:
        raise ValueError(msg)
    return f"https://{host}" + (f":{port}" if port != 443 else "")


def _public_origin(admin: dict) -> str:
    # An explicitly empty setting overrides the legacy passkey-only setting.
    raw = admin.get("public_origin", admin.get("passkey_origin")) or ""
    try:
        return normalize_public_origin(raw) if isinstance(raw, str) else ""
    except ValueError:
        return ""


def get_public_origin() -> str:
    return get_passkey_config()["passkey_origin"]


def get_admin_settings() -> dict:
    config = get_config()
    server = config.get("server") or {}
    youtube = config.get("youtube") or {}
    return {
        "server": {
            "host": server.get("host", "0.0.0.0"),
            "port": server.get("port", 8000),
        },
        "youtube": {
            "cookies_file": youtube.get("cookies_file") or "",
            "cookies_from_browser": youtube.get("cookies_from_browser") or "",
        },
        "admin": {
            "passkey_origin": _public_origin(config.get("admin") or {}),
            "passkey_count": len((config.get("admin") or {}).get("passkeys") or []),
        },
    }


def update_admin_settings(server: ServerConfig, youtube: YouTubeConfig) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        config["server"] = {**(config.get("server") or {}), **server}
        existing_youtube = dict(config.get("youtube") or {})
        existing_youtube.pop("cookies_file", None)
        existing_youtube.pop("cookies_from_browser", None)
        config["youtube"] = {
            **existing_youtube,
            **{key: value for key, value in youtube.items() if value},
        }
        _write_config(config)


def get_passkey_config() -> dict:
    with open(__get_config_file(), "r", encoding="utf-8") as f:
        admin = dict(yaml.safe_load(f).get("admin") or {})
        return {**admin, "passkey_origin": _public_origin(admin)}


def update_passkey_origin(origin: str, *, confirm_change: bool = True) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        admin = dict(config.get("admin") or {})
        previous = _public_origin(admin)
        if previous != origin:
            keys = admin.get("passkeys") or []
            if keys and not confirm_change:
                raise ValueError("更改绑定域名会退出当前 Passkey 会话，请确认后再保存")
            old_rp = urlsplit(previous).hostname
            new_rp = urlsplit(origin).hostname
            if old_rp != new_rp:
                archived = dict(admin.get("passkeys_by_rp") or {})
                if old_rp and keys:
                    archived[old_rp] = keys
                keys = archived.pop(new_rp, []) if new_rp else []
                admin["passkeys_by_rp"] = archived
                admin.pop("passkeys", None)
                if keys:
                    admin["passkeys"] = keys
            # Rotate the signer, including when a previous domain is re-enabled.
            admin.pop("passkey_secret", None)
            if keys:
                admin["passkey_secret"] = os.urandom(32).hex()
        admin["public_origin"] = origin
        admin["passkey_origin"] = (
            origin  # Keep the old configuration key usable on rollback.
        )
        config["admin"] = admin
        _write_config(config)


def add_passkey(origin: str, credential: dict) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        admin = dict(config.get("admin") or {})
        if _public_origin(admin) != origin:
            raise ValueError("域名已更改，请重新开始注册")
        keys = list(admin.get("passkeys") or [])
        if any(item["id"] == credential["id"] for item in keys):
            raise ValueError("该 Passkey 已注册")
        admin["passkeys"] = [*keys, credential]
        admin.setdefault("passkey_secret", os.urandom(32).hex())
        config["admin"] = admin
        _write_config(config)


def update_passkey_counter(
    origin: str, credential_id: str, old_count: int, new_count: int
) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        admin = config.get("admin") or {}
        if _public_origin(admin) != origin:
            raise ValueError("域名已更改")
        for key in admin.get("passkeys") or []:
            if key["id"] == credential_id and key["sign_count"] == old_count:
                key["sign_count"] = new_count
                _write_config(config)
                return
        raise ValueError("Passkey 已失效，请重试")


def get_admin_cookie_file() -> dict:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        path = (config.get("youtube") or {}).get("cookies_file")
        if not path:
            raise FileNotFoundError("未配置 Cookie 文件")
        if not Path(path).is_file():
            raise FileNotFoundError(f"Cookie 文件不存在或不是普通文件：{path}")
        with open(path, "rb") as f:
            content = f.read(1048577)
        if len(content) > 1048576:
            raise ValueError("Cookie 文件超过 1 MiB，无法在线编辑")
        return {
            "path": path,
            "content": content.decode("utf-8"),
            "revision": hashlib.sha256(content).hexdigest(),
        }


def update_admin_cookie_file(path: str, content: str, revision: str) -> str:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        configured = (config.get("youtube") or {}).get("cookies_file")
        if not configured or path != configured:
            raise ValueError("Cookie 文件路径已改变，请刷新页面")
        target = Path(configured)
        if not target.is_file():
            raise FileNotFoundError(f"Cookie 文件不存在：{configured}")
        if target.is_symlink():
            raise ValueError("请将 Cookie 文件路径指向实际文件，而不是符号链接")
        with open(target, "rb") as f:
            current = f.read(1048577)
        if hashlib.sha256(current).hexdigest() != revision:
            raise ValueError("Cookie 文件已被修改，请刷新页面后重试")
        fd, temporary = tempfile.mkstemp(dir=target.parent, prefix=f".{target.name}.")
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as f:
                f.write(content)
            os.replace(temporary, target)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
        return hashlib.sha256(content.encode("utf-8")).hexdigest()


def add_podcast(podcast: Podcast) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        podcasts = config.setdefault("podcasts", [])
        if any(item.get("name") == podcast["name"] for item in podcasts):
            raise ValueError(f"播客 {podcast['name']} 已存在")
        podcasts.append(dict(podcast))
        _write_config(config)


def update_podcast(name: str, podcast: Podcast) -> None:
    if podcast["name"] != name:
        raise ValueError("不能修改播客名称")
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        podcasts = config.get("podcasts", [])
        for index, current in enumerate(podcasts):
            if current.get("name") == name:
                podcasts[index] = {
                    **current,
                    **podcast,
                    "yt_dlp_options": current.get("yt_dlp_options") or {},
                }
                _write_config(config)
                return
        raise ValueError(f"播客 {name} 不存在")


def remove_podcast(name: str) -> None:
    with _config_lock:
        with open(__get_config_file(), "r", encoding="utf-8") as f:
            config = yaml.safe_load(f)
        podcasts = config.get("podcasts", [])
        remaining = [item for item in podcasts if item.get("name") != name]
        if len(remaining) == len(podcasts):
            raise ValueError(f"播客 {name} 不存在")
        config["podcasts"] = remaining
        _write_config(config)
