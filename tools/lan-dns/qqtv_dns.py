#!/usr/bin/env python3
import asyncio
import ipaddress
import json
import os
import re
import socket
import struct
import time
from datetime import datetime, timezone

LISTEN_HOST = os.environ.get("QQTV_DNS_LISTEN_HOST", "10.0.1.5")
LISTEN_PORT = int(os.environ.get("QQTV_DNS_LISTEN_PORT", "53"))
TCP_PORT = int(os.environ.get("QQTV_DNS_TCP_PORT", "15353"))
CONFIG_PATH = os.environ.get("QQTV_DNS_CONFIG", "/app/config.json")
STATUS_PATH = os.environ.get("QQTV_DNS_STATUS", "/app/status.json")
POLL_SECONDS = 1.0
HEARTBEAT_SECONDS = 5.0
DEFAULT_UPSTREAMS = ["127.0.0.1:53", "223.5.5.5:53", "223.6.6.6:53", "119.29.29.29:53"]
DEFAULT_CONFIG = {
    "records": [{"domain": "qqtv.qqtk.i234.me", "ip": "10.0.1.5"}],
    "upstreams": list(DEFAULT_UPSTREAMS),
    "ttl": 60,
}
_LABEL = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"
DOMAIN_RE = re.compile(r"^(?:\*\.)?" + _LABEL + r"(?:\." + _LABEL + r")*$")


def now_iso():
    return datetime.now(timezone.utc).replace(microsecond=0).isoformat().replace("+00:00", "Z")


def normalize_domain(value):
    domain = str(value or "").strip().lower().rstrip(".")
    if not domain or len(domain) > 253 or not DOMAIN_RE.match(domain):
        raise ValueError("invalid domain: %r" % (value,))
    return domain


def normalize_ipv4(value):
    ip = str(value or "").strip()
    try:
        return str(ipaddress.IPv4Address(ip))
    except ValueError:
        raise ValueError("invalid IPv4 address: %r" % (value,))


def parse_upstream(value):
    raw = str(value or "").strip()
    if not raw:
        raise ValueError("empty upstream")
    sep = "#" if "#" in raw else (":" if raw.count(":") == 1 else "")
    host, port = (raw.rsplit(sep, 1) if sep else (raw, "53"))
    host = host.strip()
    if not host or any(c in host for c in " \t/?#@[]"):
        raise ValueError("invalid upstream host: %r" % (value,))
    port_num = int(port)
    if port_num < 1 or port_num > 65535:
        raise ValueError("invalid upstream port: %r" % (value,))
    return host, port_num


def normalize_upstream_text(value):
    host, port = parse_upstream(value)
    return "%s:%d" % (host, port)


def normalize_config(raw, strict=True):
    if not isinstance(raw, dict):
        raise ValueError("config must be a JSON object")
    records_raw = raw.get("records", [])
    if not isinstance(records_raw, list):
        raise ValueError("records must be a list")
    if len(records_raw) > 200:
        raise ValueError("too many records (max 200)")
    records = []
    seen = set()
    for item in records_raw:
        if not isinstance(item, dict):
            if strict:
                raise ValueError("each record must be an object")
            continue
        try:
            domain = normalize_domain(item.get("domain"))
            ip = normalize_ipv4(item.get("ip"))
        except ValueError:
            if strict:
                raise
            continue
        if domain in seen:
            if strict:
                raise ValueError("duplicate domain: %s" % domain)
            continue
        seen.add(domain)
        records.append({"domain": domain, "ip": ip})

    upstreams_raw = raw.get("upstreams", DEFAULT_UPSTREAMS)
    if not isinstance(upstreams_raw, list):
        raise ValueError("upstreams must be a list")
    upstreams = []
    for item in upstreams_raw:
        if not isinstance(item, str):
            if strict:
                raise ValueError("each upstream must be a string")
            continue
        try:
            text = normalize_upstream_text(item)
        except ValueError:
            if strict:
                raise
            continue
        if text not in upstreams:
            upstreams.append(text)
    if len(upstreams) > 8:
        raise ValueError("too many upstreams (max 8)")
    if not upstreams:
        raise ValueError("at least one upstream is required")

    ttl_raw = raw.get("ttl", 60)
    try:
        ttl = int(ttl_raw)
    except (TypeError, ValueError):
        raise ValueError("ttl must be an integer")
    if ttl < 10 or ttl > 3600:
        raise ValueError("ttl must be between 10 and 3600")
    return {"records": records, "upstreams": upstreams, "ttl": ttl}


def load_config_sync():
    try:
        with open(CONFIG_PATH, "r", encoding="utf-8") as fh:
            raw = json.load(fh)
    except FileNotFoundError:
        return normalize_config(DEFAULT_CONFIG), ""
    return normalize_config(raw), ""


def config_stat_key():
    try:
        st = os.stat(CONFIG_PATH)
        return (st.st_mtime_ns, st.st_size)
    except OSError:
        return None


def parse_question(data):
    if len(data) < 12:
        return None
    pos = 12
    labels = []
    while pos < len(data):
        length = data[pos]
        if length == 0:
            pos += 1
            break
        if length & 0xC0 or pos + 1 + length > len(data):
            return None
        try:
            labels.append(data[pos + 1:pos + 1 + length].decode("ascii"))
        except UnicodeDecodeError:
            return None
        pos += 1 + length
    if pos + 4 > len(data):
        return None
    qtype = int.from_bytes(data[pos:pos + 2], "big")
    qclass = int.from_bytes(data[pos + 2:pos + 4], "big")
    return ".".join(labels).lower().rstrip("."), qtype, qclass, pos + 4


def local_response(query, qtype, qend, ip, ttl):
    rd = (query[2] & 0x01) << 8
    flags = 0x8480 | rd
    question = query[12:qend]
    if qtype in (1, 255):
        answer = (
            b"\xc0\x0c"
            + struct.pack("!HHIH", 1, 1, int(ttl), 4)
            + socket.inet_aton(ip)
        )
        header = query[:2] + struct.pack("!HHHHH", flags, 1, 1, 0, 0)
        return header + question + answer
    header = query[:2] + struct.pack("!HHHHH", flags, 1, 0, 0, 0)
    return header + question


def servfail_response(query):
    if len(query) < 12:
        return b""
    parsed = parse_question(query)
    rd = (query[2] & 0x01) << 8
    flags = 0x8080 | rd | 2
    if parsed:
        question = query[12:parsed[3]]
        return query[:2] + struct.pack("!HHHHH", flags, 1, 0, 0, 0) + question
    return query[:2] + struct.pack("!HHHHH", flags, 0, 0, 0, 0)


def find_local_ip(name, records):
    exact = None
    wildcard = None
    for rec in records:
        domain = rec["domain"]
        if domain.startswith("*."):
            suffix = domain[2:]
            if name.endswith("." + suffix) and wildcard is None:
                wildcard = rec["ip"]
        elif name == domain:
            exact = rec["ip"]
    return exact if exact is not None else wildcard


def forward_udp_blocking(query, upstreams):
    for host, port in upstreams:
        sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        sock.settimeout(1.2)
        try:
            sock.sendto(query, (host, port))
            data, _ = sock.recvfrom(4096)
            if data:
                return data
        except OSError:
            pass
        finally:
            sock.close()
    return None


async def forward_tcp(query, upstreams):
    for host, port in upstreams:
        writer = None
        try:
            reader, writer = await asyncio.wait_for(asyncio.open_connection(host, port), 1.5)
            writer.write(struct.pack("!H", len(query)) + query)
            await writer.drain()
            length = await asyncio.wait_for(reader.readexactly(2), 1.5)
            size = int.from_bytes(length, "big")
            if 0 < size <= 65535:
                return await asyncio.wait_for(reader.readexactly(size), 1.5)
        except (OSError, asyncio.TimeoutError, asyncio.IncompleteReadError):
            pass
        finally:
            if writer is not None:
                writer.close()
                try:
                    await writer.wait_closed()
                except Exception:
                    pass
    return None


STATE = {
    "config": normalize_config(DEFAULT_CONFIG),
    "stat": config_stat_key(),
    "last_error": "",
    "started_at": now_iso(),
    "reloaded_at": now_iso(),
    "stats": {"queries": 0, "localHits": 0, "forwarded": 0, "failures": 0},
}


def parsed_upstreams(config):
    out = []
    for item in config.get("upstreams", []):
        try:
            out.append(parse_upstream(item))
        except ValueError:
            continue
    return out or [parse_upstream(item) for item in DEFAULT_UPSTREAMS]


def write_status_sync():
    config = STATE["config"]
    data = {
        "ok": True,
        "service": "qqtv-lan-dns",
        "listenHost": LISTEN_HOST,
        "listenPort": LISTEN_PORT,
        "tcpPort": TCP_PORT,
        "configPath": CONFIG_PATH,
        "startedAt": STATE["started_at"],
        "updatedAt": now_iso(),
        "reloadedAt": STATE["reloaded_at"],
        "records": config["records"],
        "upstreams": config["upstreams"],
        "ttl": config["ttl"],
        "stats": STATE["stats"],
        "lastError": STATE["last_error"],
        "pid": os.getpid(),
    }
    try:
        tmp = STATUS_PATH + ".tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(data, fh, ensure_ascii=False, indent=2)
            fh.write("\n")
        os.replace(tmp, STATUS_PATH)
    except OSError as exc:
        print("status write failed: %s" % exc, flush=True)


def reload_config_sync():
    key = config_stat_key()
    STATE["stat"] = key
    try:
        config, _ = load_config_sync()
        STATE["config"] = config
        STATE["last_error"] = ""
        STATE["reloaded_at"] = now_iso()
        print("config reloaded: %d records, %d upstreams, ttl=%d" % (len(config["records"]), len(config["upstreams"]), config["ttl"]), flush=True)
    except Exception as exc:
        STATE["last_error"] = str(exc)
        print("config reload failed (keeping previous config): %s" % exc, flush=True)


async def resolve(query, tcp=False):
    parsed = parse_question(query)
    config = STATE["config"]
    STATE["stats"]["queries"] += 1
    if parsed:
        name, qtype, qclass, qend = parsed
        if qclass == 1:
            ip = find_local_ip(name, config["records"])
            if ip:
                STATE["stats"]["localHits"] += 1
                return local_response(query, qtype, qend, ip, config.get("ttl", 60))
    upstreams = parsed_upstreams(config)
    STATE["stats"]["forwarded"] += 1
    if tcp:
        response = await forward_tcp(query, upstreams)
    else:
        response = await asyncio.to_thread(forward_udp_blocking, query, upstreams)
    if not response:
        STATE["stats"]["failures"] += 1
        return servfail_response(query)
    return response


class UDPServer(asyncio.DatagramProtocol):
    def connection_made(self, transport):
        self.transport = transport

    def datagram_received(self, data, addr):
        asyncio.create_task(self.handle(data, addr))

    async def handle(self, data, addr):
        try:
            response = await resolve(data, tcp=False)
        except Exception:
            STATE["stats"]["failures"] += 1
            response = servfail_response(data)
        if response:
            self.transport.sendto(response, addr)


async def handle_tcp(reader, writer):
    try:
        length = await asyncio.wait_for(reader.readexactly(2), 5.0)
        size = int.from_bytes(length, "big")
        if 0 < size <= 4096:
            query = await asyncio.wait_for(reader.readexactly(size), 5.0)
            response = await resolve(query, tcp=True)
            if response:
                writer.write(struct.pack("!H", len(response)) + response)
                await writer.drain()
    except (OSError, asyncio.TimeoutError, asyncio.IncompleteReadError):
        pass
    finally:
        try:
            writer.close()
            await writer.wait_closed()
        except Exception:
            pass


async def watch_config():
    while True:
        await asyncio.sleep(POLL_SECONDS)
        key = await asyncio.to_thread(config_stat_key)
        if key != STATE["stat"]:
            await asyncio.to_thread(reload_config_sync)
            await asyncio.to_thread(write_status_sync)


async def heartbeat():
    while True:
        await asyncio.sleep(HEARTBEAT_SECONDS)
        await asyncio.to_thread(write_status_sync)


async def main():
    initial_key = await asyncio.to_thread(config_stat_key)
    STATE["stat"] = initial_key
    try:
        config, _ = await asyncio.to_thread(load_config_sync)
        STATE["config"] = config
    except Exception as exc:
        STATE["last_error"] = str(exc)
        print("config load failed (using defaults): %s" % exc, flush=True)

    loop = asyncio.get_running_loop()
    udp_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    udp_sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    udp_sock.bind((LISTEN_HOST, LISTEN_PORT))
    udp_sock.setblocking(False)
    transport, _ = await loop.create_datagram_endpoint(UDPServer, sock=udp_sock)
    server = None
    try:
        server = await asyncio.start_server(handle_tcp, "0.0.0.0", TCP_PORT)
    except OSError as exc:
        print("tcp listener not bound on 0.0.0.0:%d (%s)" % (TCP_PORT, exc), flush=True)
    write_status_sync()
    watcher = asyncio.create_task(watch_config())
    beat = asyncio.create_task(heartbeat())
    config = STATE["config"]
    print("qqtv-lan-dns ready: %s:%d udp, %s:%d tcp, records=%d upstreams=%s" % (
        LISTEN_HOST, LISTEN_PORT, LISTEN_HOST, TCP_PORT, len(config["records"]), ",".join(config["upstreams"])), flush=True)
    try:
        if server is not None:
            async with server:
                await server.serve_forever()
        else:
            await asyncio.Event().wait()
    finally:
        watcher.cancel()
        beat.cancel()
        transport.close()


if __name__ == "__main__":
    asyncio.run(main())
