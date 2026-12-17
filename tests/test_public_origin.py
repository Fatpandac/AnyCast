# -*- coding: utf-8 -*-
from pathlib import Path

import pytest
import yaml

from src import passkeys
from test_inbox import client as inbox_client

client = inbox_client
CONFIG = "/api/admin/settings/public-origin"
ADMIN = ("admin", "test-only")
LAN_ORIGIN = {"Origin": "http://testserver", "X-AnyCast-Admin": "public-origin"}
PUBLIC = "https://pod.example:8443"


def bind(client, origin, **extra):
    return client.put(
        CONFIG, auth=ADMIN, headers=LAN_ORIGIN, json={"origin": origin, **extra}
    )


@pytest.mark.parametrize(
    "invalid",
    [
        "http://pod.example",
        "https://pod.example/path",
        "https://user@pod.example",
        "https://pod.example?",
        "https://pod.example#",
        "https://pod.example//",
        "https://pod.example:65536",
        "https://pod..example",
        "https://127.0.0.1",
        "https://pod.example\\other",
        "https://www.youtube.com",
    ],
)
def test_binding_rejects_non_origins(client, invalid):
    assert bind(client, invalid).status_code == 422


def test_bound_origin_drives_passkeys_installer_feed_and_same_origin_token_pairing(
    client,
):
    assert client.put(CONFIG, auth=ADMIN, json={"origin": PUBLIC}).status_code == 403
    assert bind(client, " HTTPS://POD.Example:8443/ ").status_code == 200
    assert client.get("/api/public-origin").json()["public_origin"] == PUBLIC

    untrusted = {
        "Origin": "http://testserver",
        "X-Forwarded-Host": "pod.example:8443",
        "X-Forwarded-Proto": "https",
    }
    assert (
        client.post(
            "/api/admin/passkeys/register/options", auth=ADMIN, headers=untrusted
        ).status_code
        == 403
    )
    via_tunnel = {"Host": "pod.example:8443", "Origin": PUBLIC}
    registration = client.post(
        "/api/admin/passkeys/register/options", auth=ADMIN, headers=via_tunnel
    )
    assert registration.status_code == 200
    assert registration.json()["rp"]["id"] == "pod.example"
    assert (
        client.post(
            "/api/admin/passkeys/register/options",
            auth=ADMIN,
            headers={**via_tunnel, "Origin": "https://pod.example"},
        ).status_code
        == 403
    )

    from_lan = client.get("/inbox/install.user.js", follow_redirects=False)
    assert (
        from_lan.status_code == 303
        and from_lan.headers["location"] == PUBLIC + "/admin/inbox"
    )
    response = client.get(
        "/inbox/install.user.js", headers={"Host": "pod.example:8443"}
    )
    assert response.status_code == 200
    assert "https://pod.example/admin/inbox*" in response.text
    assert '"origin": "https://pod.example:8443"' in response.text
    assert PUBLIC + "/inbox/feed.xml" in client.get("/inbox/feed.xml").text

    marker = {"X-AnyCast-Admin": "inbox-tokens"}
    assert (
        client.post(
            "/api/admin/inbox/tokens",
            auth=ADMIN,
            headers={"Origin": "http://testserver", **marker},
        ).status_code
        == 403
    )
    assert (
        client.post(
            "/api/admin/inbox/tokens", auth=ADMIN, headers={**via_tunnel, **marker}
        ).status_code
        == 201
    )


def test_legacy_origin_migrates_credentials_without_silent_loss_or_open_redirect(
    client,
):
    stored = {"id": "fixture", "public_key": "test-only", "sign_count": 3}
    path = Path("config.yaml")
    path.write_text(
        yaml.safe_dump(
            {
                "podcasts": [],
                "admin": {
                    "passkey_origin": "https://old.example",
                    "passkeys": [stored],
                    "passkey_secret": "ab" * 32,
                },
            }
        )
    )
    old_session = passkeys.make_session("https://old.example")
    assert (
        client.get("/api/public-origin").json()["public_origin"]
        == "https://old.example"
    )
    assert bind(client, PUBLIC).status_code == 409
    assert bind(client, PUBLIC, confirm_change=True).json()["passkey_count"] == 0
    assert (
        client.get(
            "/admin/basic?next=https://elsewhere.example",
            auth=ADMIN,
            follow_redirects=False,
        ).headers["location"]
        == "/admin"
    )
    assert (
        bind(client, "https://old.example", confirm_change=True).json()["passkey_count"]
        == 1
    )
    assert yaml.safe_load(path.read_text())["admin"]["passkeys"] == [stored]
    assert (
        client.get(
            "https://old.example/api/admin/settings",
            headers={"Cookie": "anycast_session=" + old_session},
        ).status_code
        == 401
    )

    assert (
        client.get("/admin/inbox", follow_redirects=False).headers["location"]
        == "/admin/login?next=inbox"
    )
    assert (
        client.get(
            "/admin/basic?next=inbox", auth=ADMIN, follow_redirects=False
        ).headers["location"]
        == "/admin/inbox"
    )
