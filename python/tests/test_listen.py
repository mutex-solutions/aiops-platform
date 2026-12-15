# SPDX-License-Identifier: Apache-2.0
"""The listen forms of `serve()` and the bounds of `Identify` at start (ADR-041 decisions
19 and 23; lane S4, commit 1).

Each case is one refusal of decision 23, with the reason it must give, and the two bounds
of `Identify` that `serve()` refuses before it listens (G4-D19). Every case is marked
`xfail(strict=True)` until the commit that makes it pass removes the mark (ADR-063
decision 29).
"""

from __future__ import annotations

import os

import pytest

import sys

try:  # the commit before serve() exists: every case is marked expected to fail
    from aiops_sdk import _listen
    from aiops_sdk import serve as _serve_function

    serve = sys.modules["aiops_sdk.serve"]
except ImportError:
    _listen = serve = None


def credentials(directory, *, kernel: bytes = b"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"):
    """credentials writes the three files of the instance's directory."""
    directory.mkdir()
    (directory / "key.pem").write_bytes(b"a key\n")
    (directory / "cert.pem").write_bytes(b"a certificate\n")
    (directory / "kernel.pem").write_bytes(kernel)
    return directory


def test_no_listen_address_is_refused():
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({})
    assert str(caught.value) == "no listen address: AIOPS_REMOTE_LISTEN is not set"


def test_a_tcp_address_with_no_credential_directory_is_refused():
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: "127.0.0.1:7443"})
    assert str(caught.value) == (
        "a TCP address with no credential directory: AIOPS_REMOTE_LISTEN names 127.0.0.1:7443 and AIOPS_REMOTE_CREDENTIALS is not set"
    )


def test_a_unix_socket_with_a_credential_directory_is_refused(tmp_path):
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: str(tmp_path / "s.sock"), _listen.CREDENTIALS: str(tmp_path)})
    assert str(caught.value) == (
        f"a Unix socket with a credential directory: AIOPS_REMOTE_LISTEN names the socket {tmp_path / 's.sock'} and AIOPS_REMOTE_CREDENTIALS is set"
    )


def test_a_socket_directory_of_another_mode_is_refused(tmp_path):
    socket = tmp_path / "run"
    socket.mkdir(mode=0o755)
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: str(socket / "s.sock")})
    assert str(caught.value) == f"the socket directory {socket} is of mode 0755, not 0700"


def test_a_socket_directory_of_another_owner_is_refused(tmp_path, monkeypatch):
    socket = tmp_path / "run"
    socket.mkdir(mode=0o700)
    real = os.stat

    def stat(path, *args, **kwargs):
        info = real(path, *args, **kwargs)
        if path == str(socket):
            return os.stat_result(
                (info.st_mode, info.st_ino, info.st_dev, info.st_nlink, info.st_uid + 1, info.st_gid, info.st_size, info.st_atime, info.st_mtime, info.st_ctime)
            )
        return info

    monkeypatch.setattr(_listen.os, "stat", stat)
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: str(socket / "s.sock")})
    assert str(caught.value) == f"the socket directory {socket} is not owned by the user of the process"


def test_a_credential_directory_that_lacks_a_file_is_refused(tmp_path):
    directory = credentials(tmp_path / "creds")
    (directory / "cert.pem").unlink()
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: "127.0.0.1:7443", _listen.CREDENTIALS: str(directory)})
    assert str(caught.value) == f"the credential directory {directory} lacks cert.pem"


def test_a_kernel_file_that_holds_no_certificate_is_refused(tmp_path):
    directory = credentials(tmp_path / "creds", kernel=b"not a certificate\n")
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: "127.0.0.1:7443", _listen.CREDENTIALS: str(directory)})
    assert str(caught.value).startswith(f"the credential directory {directory}: kernel.pem holds no certificate")


@pytest.mark.parametrize("scheme", ["unix", "uds"])
def test_a_unix_value_is_read_as_the_unix_form_and_its_directory_checked(tmp_path, scheme):
    run = tmp_path / "run"
    run.mkdir(mode=0o755)
    address = f"{scheme}:{run}/s.sock"
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: address})
    assert str(caught.value) == f"the socket directory {run} is of mode 0755, not 0700"


def test_a_unix_value_with_a_credential_directory_is_refused(tmp_path):
    directory = credentials(tmp_path / "creds")
    run = tmp_path / "run"
    run.mkdir(mode=0o777)
    address = f"unix:{run}/s.sock"
    with pytest.raises(_listen.StartupError) as caught:
        _listen.listen({_listen.LISTEN: address, _listen.CREDENTIALS: str(directory)})
    assert str(caught.value) == (
        f"a Unix socket with a credential directory: AIOPS_REMOTE_LISTEN names the socket {address} and AIOPS_REMOTE_CREDENTIALS is set"
    )


def test_the_unix_form_is_read(tmp_path):
    socket = tmp_path / "run"
    socket.mkdir(mode=0o700)
    form = _listen.listen({_listen.LISTEN: str(socket / "s.sock")})
    assert form == _listen.Listener(str(socket / "s.sock"), True, None)


def test_the_tls_form_reads_the_three_files_once(tmp_path):
    directory = credentials(tmp_path / "creds")
    form = _listen.listen({_listen.LISTEN: "127.0.0.1:7443", _listen.CREDENTIALS: str(directory)})
    assert not form.unix
    assert form.credentials.kernel_der == b"\x00\x00\x00"
    (directory / "key.pem").write_bytes(b"another key\n")
    assert form.credentials.key == b"a key\n", "the three files are read once, at start"


@pytest.mark.xfail(strict=True, reason="expectfail: an Identify field that is not valid UTF-8 is not refused naming the field")
def test_a_field_of_identify_not_valid_utf8_is_refused_naming_the_field():
    """An Identify field not valid UTF-8 is refused at start naming the field (ADR-041 decision 35; G4-D18)."""
    for field, call in (
        ("aiops.remote.v0.Identify.version", lambda: serve.identify_bounds("1\ud800", [])),
        ("aiops.remote.v0.Identify.definitions", lambda: serve.identify_bounds("1.0.0", ["e\ud800"])),
        ("aiops.remote.v0.Identify.plugin", lambda: serve.identify_bounds("1.0.0", ["echoers@0.2"], "p\ud800")),
    ):
        with pytest.raises(_listen.StartupError) as caught:
            call()
        assert field in str(caught.value)


def test_a_version_over_its_bound_is_refused_at_start():
    with pytest.raises(_listen.StartupError) as caught:
        serve.identify_bounds("v" * 65, ["echoers@0.2"])
    assert str(caught.value) == "the version of plugin.yaml is of 65 bytes, over the bound of 64"


def test_more_than_its_bound_of_definitions_is_refused_at_start():
    with pytest.raises(_listen.StartupError) as caught:
        serve.identify_bounds("1.0.0", [f"def{i}@0.1" for i in range(65)])
    assert str(caught.value) == "the plugin names 65 definitions, over the bound of 64"


def test_a_definition_over_its_bound_is_refused_at_start():
    with pytest.raises(_listen.StartupError) as caught:
        serve.identify_bounds("1.0.0", ["d" * 129])
    assert str(caught.value) == f"the definition {'d' * 129} is over the bound of 128 bytes"


def test_the_bounds_hold_at_their_values():
    serve.identify_bounds("v" * 64, [f"def{i}@0.1" for i in range(64)])
