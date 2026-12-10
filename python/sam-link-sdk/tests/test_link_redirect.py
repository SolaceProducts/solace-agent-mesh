# Copyright Solace Corporation
#
# Use of this software is governed by the Apache License, Version 2.0
# (Apache-2.0) included in the LICENSE-APACHE file.

"""The agent link's connect refuses a redirect off the address it was given, on the websockets release installed."""

from __future__ import annotations

import pytest

pytest.importorskip("websockets")

from websockets.datastructures import Headers
from websockets.exceptions import InvalidStatus
from websockets.http11 import Response

from sam_link_sdk.link.connection import RedirectRefused, _connect_without_leaving_the_origin

URL = "wss://gateway.example.com/gw/agent-link/v1/connect"


def redirect(status: int, location: str) -> InvalidStatus:
    return InvalidStatus(Response(status, "Redirect", Headers({"Location": location}), b""))


def client() -> object:
    return _connect_without_leaving_the_origin()(URL, additional_headers={"Authorization": "Bearer token"})


@pytest.mark.parametrize(
    "location",
    [
        "wss://elsewhere.example.com/gw/agent-link/v1/connect",
        "wss://gateway.example.com:8443/gw/agent-link/v1/connect",
    ],
)
def test_a_redirect_to_another_host_or_port_is_refused(location):
    target = client().process_redirect(redirect(302, location))
    assert isinstance(target, RedirectRefused)


def test_a_redirect_within_the_same_origin_is_followed():
    target = client().process_redirect(redirect(307, "/gw/agent-link/v2/connect"))
    assert target == "wss://gateway.example.com/gw/agent-link/v2/connect"


def test_a_redirect_to_clear_text_is_refused():
    target = client().process_redirect(redirect(302, "ws://gateway.example.com/gw/agent-link/v1/connect"))
    assert isinstance(target, Exception)


def test_a_refusal_that_is_not_a_redirect_passes_through_unchanged():
    refusal = InvalidStatus(Response(401, "Unauthorized", Headers(), b""))
    assert client().process_redirect(refusal) is refusal
