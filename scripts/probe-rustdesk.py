"""Bounded RustDesk wire-protocol checks; not a desktop/P2P acceptance test.

Uses the official RendezvousMessage schema and RustDesk TCP BytesCodec.
UDP sends an unknown random peer ID without RegisterPk, so it does not bind
a persistent device. Optional --key is the server's PUBLIC key, not a secret.
Does not change system proxy settings. A TUN can still intercept raw sockets.
"""

import argparse
import datetime
import json
import socket
import uuid


def varint(value):
    result = bytearray()
    while value >= 128:
        result.append((value & 127) | 128)
        value >>= 7
    result.append(value)
    return bytes(result)


def field(number, value):
    return varint((number << 3) | 2) + varint(len(value)) + value


def frame(data):
    for size in range(1, 5):
        if len(data) < (1 << (8 * size - 2)):
            return ((len(data) << 2) | (size - 1)).to_bytes(size, "little") + data
    raise ValueError("frame too large")


def read_exact(connection, count):
    result = b""
    while len(result) < count:
        part = connection.recv(count - len(result))
        if not part:
            raise EOFError("peer closed before complete response")
        result += part
    return result


def read_frame(connection):
    first = read_exact(connection, 1)
    length = (first[0] & 3) + 1
    header = first + read_exact(connection, length - 1)
    size = int.from_bytes(header, "little") >> 2
    if size > 4096:
        raise ValueError("unexpectedly large response")
    return read_exact(connection, size)


def run(args):
    results = []

    def record(name, operation):
        try:
            detail = operation()
            result = {"check": name, "ok": True, "detail": detail}
        except Exception as error:
            result = {"check": name, "ok": False,
                      "detail": type(error).__name__ + ": " + str(error)}
        results.append(result)
        print(json.dumps(result, ensure_ascii=False), flush=True)

    def connect(port):
        connection = socket.create_connection((args.host, port), args.timeout)
        connection.settimeout(args.timeout)
        return connection

    def nat(port):
        with connect(port) as connection:
            connection.sendall(frame(field(20, b"")))
            response = read_frame(connection)
            if not response.startswith(b"\xaa\x01"):
                raise ValueError("response is not TestNatResponse: " + response.hex())
            return {"response_hex": response.hex()}

    def udp():
        peer_id = ("nexodesk-probe-" + uuid.uuid4().hex).encode()
        packet = field(6, field(1, peer_id))
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as connection:
            connection.settimeout(args.timeout)
            connection.connect((args.host, 21116))
            connection.send(packet)
            response = connection.recv(4096)
            if response != b"\x3a\x02\x10\x01":
                raise ValueError("unexpected RegisterPeerResponse: " + response.hex())
            return {"response_hex": response.hex(), "request_pk": True}

    def relay():
        pair_id = uuid.uuid4().hex.encode()
        packet = frame(field(18, field(2, pair_id) + field(6, args.key.encode())))
        marker = b"NEXODESK-RELAY-CHECK-" + uuid.uuid4().hex.encode()
        with connect(21117) as first, connect(21117) as second:
            first.sendall(packet)
            second.sendall(packet)
            first.sendall(marker)
            if read_exact(second, len(marker)) != marker:
                raise ValueError("forward relay data mismatch")
            second.sendall(marker)
            if read_exact(first, len(marker)) != marker:
                raise ValueError("reverse relay data mismatch")
            return {"bidirectional_payload_bytes": len(marker) * 2}

    print(json.dumps({"host": args.host,
                      "time_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
                      "scope": "protocol only; no desktop or P2P session"}), flush=True)
    record("TCP 21115 NAT", lambda: nat(21115))
    record("TCP 21116 NAT", lambda: nat(21116))
    record("UDP 21116 registration response", udp)
    if args.key:
        record("TCP 21117 authenticated relay", relay)
    return 0 if all(result["ok"] for result in results) else 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", default="47.106.192.155")
    parser.add_argument("--key", help="RustDesk server PUBLIC key for relay check")
    parser.add_argument("--timeout", type=float, default=6)
    raise SystemExit(run(parser.parse_args()))
