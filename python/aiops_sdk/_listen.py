# SPDX-License-Identifier: Apache-2.0
"""The two listen forms of `serve()` (ADR-041 decisions 21, 23 and 24; G4-D20).

With TLS, `AIOPS_REMOTE_LISTEN` is a TCP address and `AIOPS_REMOTE_CREDENTIALS` names the
instance's directory, whose three files are read once at start: the instance's key and
certificate, and the kernel's certificate, `kernel.pem`, which the dialler must present.
Without TLS, for a check runner, `AIOPS_REMOTE_LISTEN` is the path of a Unix socket in a
directory of mode 0700 that the user of the process owns, and `AIOPS_REMOTE_CREDENTIALS`
is not set. Every other combination refuses to start and names what is wrong, and no
option serves TCP in plaintext.
"""

from __future__ import annotations

import base64
import os
import stat
from typing import NamedTuple

import grpc

#: The two variables that the unit template sets and no artifact can set (decision 23).
LISTEN = "AIOPS_REMOTE_LISTEN"
CREDENTIALS = "AIOPS_REMOTE_CREDENTIALS"

#: The files of the instance's directory (decision 23).
NAMES = ("key.pem", "cert.pem", "kernel.pem")

#: The schemes that name the Unix form of a listen value.
SCHEMES = ("unix:", "uds:")


class StartupError(Exception):
    """A refusal of the start of `serve()`: the text names what is wrong."""


class Credentials(NamedTuple):
    """The three files of the instance's directory, read once at start (G4-D20)."""

    key: bytes
    cert: bytes
    kernel: bytes
    kernel_der: bytes


class Listener(NamedTuple):
    """The one form of decision 23 that `serve()` listens in."""

    address: str
    unix: bool
    credentials: Credentials | None

    def add(self, server) -> None:
        """add binds server to the form, and refuses a port that it does not open."""
        port = server.add_insecure_port("unix:" + self.address) if self.unix else server.add_secure_port(self.address, tls(self.credentials))
        if port == 0:
            raise StartupError(f"the listener {self.address} is not opened")


def listen(environ=os.environ) -> Listener:
    """listen reads the two variables and returns the form of decision 23 that they name."""
    address, directory = environ.get(LISTEN, ""), environ.get(CREDENTIALS, "")
    if address == "":
        raise StartupError(f"no listen address: {LISTEN} is not set")
    for scheme in SCHEMES:
        if address.startswith(scheme):
            if directory != "":
                raise StartupError(f"a Unix socket with a credential directory: {LISTEN} names the socket {address} and {CREDENTIALS} is set")
            path = address[len(scheme):]
            own_dir(os.path.dirname(path))
            return Listener(path, True, None)
    if os.path.isabs(address) and directory != "":
        raise StartupError(f"a Unix socket with a credential directory: {LISTEN} names the socket {address} and {CREDENTIALS} is set")
    if os.path.isabs(address):
        own_dir(os.path.dirname(address))
        return Listener(address, True, None)
    if directory == "":
        raise StartupError(f"a TCP address with no credential directory: {LISTEN} names {address} and {CREDENTIALS} is not set")
    return Listener(address, False, read_credentials(directory))


def read_credentials(directory: str) -> Credentials:
    """read_credentials reads the three files of the directory, once, and parses the kernel's certificate."""
    files, errs = {}, []
    for name in NAMES:
        path = os.path.join(directory, name)
        try:
            with open(path, "rb") as f:
                files[name] = f.read()
        except FileNotFoundError:
            errs.append(f"the credential directory {directory} lacks {name}")
        except OSError as exc:
            errs.append(f"the credential directory {directory}: {name}: {exc}")
    if errs:
        raise StartupError("\n".join(errs))
    try:
        der = pem_der(files["kernel.pem"])
    except ValueError as exc:
        raise StartupError(f"the credential directory {directory}: kernel.pem holds no certificate: {exc}") from None
    return Credentials(files["key.pem"], files["cert.pem"], files["kernel.pem"], der)


def own_dir(directory: str) -> None:
    """own_dir refuses a socket directory that is no directory of mode 0700 owned by the user of the process."""
    try:
        info = os.stat(directory)
    except OSError as exc:
        raise StartupError(f"the socket directory: {exc}") from None
    if not stat.S_ISDIR(info.st_mode):
        raise StartupError(f"the socket directory {directory} is not a directory")
    if stat.S_IMODE(info.st_mode) != 0o700:
        raise StartupError(f"the socket directory {directory} is of mode {stat.S_IMODE(info.st_mode):#o}, not 0700".replace("0o", "0"))
    if info.st_uid != os.getuid():
        raise StartupError(f"the socket directory {directory} is not owned by the user of the process")


def tls(credentials: Credentials):
    """tls is the TLS of decision 21: TLS 1.3, the instance's pair, and the kernel's certificate as the only root.

    The library verifies the dialler against `kernel.pem` alone, and `serve()` compares
    the certificate that it presented with `kernel.pem` once more, in every generated
    handler (decision 21; G4-D48).
    """
    try:
        return grpc.ssl_server_credentials(
            ((credentials.key, credentials.cert),), root_certificates=credentials.kernel, require_client_auth=True
        )
    except Exception as exc:  # the library refuses the instance's pair or the kernel's certificate
        raise StartupError(f"the TLS of the instance's directory: {exc}") from None


def pem_der(pem: bytes) -> bytes:
    """pem_der returns the DER encoding of the one certificate that a PEM block holds."""
    begin, end = b"-----BEGIN CERTIFICATE-----", b"-----END CERTIFICATE-----"
    i, j = pem.find(begin), pem.find(end)
    if i < 0 or j < i:
        raise ValueError("no PEM block")
    try:
        return base64.b64decode(b"".join(pem[i + len(begin) : j].split()), validate=True)
    except ValueError as exc:
        raise ValueError(str(exc)) from None
