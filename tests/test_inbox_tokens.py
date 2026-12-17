# -*- coding: utf-8 -*-
import re
from contextlib import closing

from test_inbox import API, AUTH, YOUTUBE
from test_inbox import client as inbox_client

from src import database

# Register the standard isolated inbox fixture in this test module.
client = inbox_client

TOKENS = "/api/admin/inbox/tokens"
ADMIN = ("admin", "test-only")
HEADERS = {"Origin": "http://testserver", "X-AnyCast-Admin": "inbox-tokens"}


def test_admin_issues_hashed_submission_token_and_revokes_it(client):
    issued = client.post(TOKENS, headers=HEADERS, auth=ADMIN)
    assert issued.status_code == 201
    item = issued.json()
    raw = item["token"]
    assert len(raw) >= 60
    assert item["created_at"].endswith("Z")
    assert issued.headers["cache-control"] == "no-store"

    listed = client.get(TOKENS, auth=ADMIN)
    assert listed.json() == {
        "items": [{"id": item["id"], "created_at": item["created_at"]}],
        "legacy_env_enabled": True,
    }
    assert raw not in listed.text and listed.headers["cache-control"] == "no-store"
    with closing(database.inbox_connection()) as db:
        data = db.execute("SELECT * FROM inbox_token").fetchone()
        assert data is not None
        assert re.fullmatch(r"[0-9a-f]{64}", data["digest"])
        assert raw not in str(tuple(data))

    token_header = {"Authorization": "Bearer " + raw}
    assert client.get("/api/admin/inbox", headers=token_header).status_code == 401
    assert (
        client.post(API, headers=token_header, params={"url": YOUTUBE}).status_code
        == 202
    )
    assert (
        client.delete(f"{TOKENS}/{item['id']}", auth=ADMIN, headers=HEADERS).status_code
        == 204
    )
    assert (
        client.post(API, headers=token_header, params={"url": YOUTUBE}).status_code
        == 401
    )
    assert client.post(API, headers=AUTH, params={"url": YOUTUBE}).status_code == 202
    assert client.get(TOKENS, auth=ADMIN).json()["items"] == []


def test_token_mutations_require_same_origin_and_admin(client):
    assert client.get(TOKENS).status_code == 401
    assert client.get(TOKENS, headers=AUTH).status_code == 401
    assert client.post(TOKENS, headers=HEADERS).status_code == 401
    assert client.post(TOKENS, auth=ADMIN).status_code == 403
    assert (
        client.post(
            TOKENS, auth=ADMIN, headers={"Origin": "http://testserver"}
        ).status_code
        == 403
    )
    foreign = {**HEADERS, "Origin": "https://other.example"}
    assert client.post(TOKENS, auth=ADMIN, headers=foreign).status_code == 403
    item = client.post(TOKENS, auth=ADMIN, headers=HEADERS).json()
    assert (
        client.delete(f"{TOKENS}/{item['id']}", auth=ADMIN, headers=foreign).status_code
        == 403
    )


def test_installer_is_site_specific_but_contains_no_credentials(client):
    issued = client.post(TOKENS, auth=ADMIN, headers=HEADERS).json()
    response = client.get("https://pod.example/inbox/install.user.js")
    assert (
        response.status_code == 200 and response.headers["cache-control"] == "no-store"
    )
    assert "// @match        https://pod.example/admin/inbox*" in response.text
    assert "// @connect      pod.example" in response.text
    assert issued["token"] not in response.text
    assert "test-only" not in response.text
    assert not client.get("http://pod.example/inbox/install.user.js").is_success
    assert not client.get("https://www.youtube.com/inbox/install.user.js").is_success
    assert client.get("http://127.0.0.1:8001/inbox/install.user.js").is_success
