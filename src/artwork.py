# -*- coding: utf-8 -*-
import hashlib
import re
import subprocess
import tempfile
from pathlib import Path
from time import monotonic

import httpx

# shortcut: keep converted covers on disk; add eviction if retained covers grow too large.
_CACHE_DIR = Path("downloads/.artwork")
_MAX_WEBP_BYTES = 2 * 1024 * 1024


def youtube_webp_key(url: str | None) -> str | None:
    if not url or not re.fullmatch(
        r"https://i\.ytimg\.com/vi_webp/[A-Za-z0-9_-]{11}/[A-Za-z0-9_-]{1,40}\.webp",
        url,
    ):
        return None
    return hashlib.sha256(url.encode()).hexdigest()


def get_youtube_jpg(url: str) -> Path:
    if not (key := youtube_webp_key(url)):
        raise ValueError("Unsupported YouTube artwork URL")
    path = _CACHE_DIR / f"{key}.jpg"
    if path.is_file():
        return path

    webp = bytearray()
    deadline = monotonic() + 10
    with httpx.stream("GET", url, timeout=5, follow_redirects=False) as response:
        response.raise_for_status()
        for chunk in response.iter_raw():
            if len(webp) + len(chunk) > _MAX_WEBP_BYTES or monotonic() > deadline:
                raise ValueError("YouTube artwork download exceeded its limits")
            webp.extend(chunk)
    if not (webp.startswith(b"RIFF") and webp[8:12] == b"WEBP"):
        raise ValueError("YouTube artwork is not WebP")

    jpg = subprocess.run(
        [
            "ffmpeg",
            "-v",
            "error",
            "-nostdin",
            "-f",
            "webp_pipe",
            "-max_pixels",
            "4000000",
            "-threads",
            "1",
            "-i",
            "pipe:0",
            "-frames:v",
            "1",
            "-threads",
            "1",
            "-c:v",
            "mjpeg",
            "-f",
            "image2pipe",
            "pipe:1",
        ],
        input=webp,
        capture_output=True,
        check=True,
        timeout=10,
    ).stdout
    if not jpg.startswith(b"\xff\xd8"):
        raise ValueError("ffmpeg returned no JPEG artwork")

    _CACHE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=_CACHE_DIR, delete=False) as tmp:
        temporary = Path(tmp.name)
        try:
            tmp.write(jpg)
            tmp.close()
            temporary.replace(path)
        finally:
            temporary.unlink(missing_ok=True)
    return path
