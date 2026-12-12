#!/usr/bin/env python3
"""Compile gettext .po files into LuCI .lmo binaries / 将 gettext .po 文件编译为 LuCI .lmo 二进制翻译文件。"""

import re
import struct
import sys

MASK32 = 0xFFFFFFFF


def to_signed_byte(byte_value: int) -> int:
    return byte_value - 256 if byte_value >= 128 else byte_value


def sfh_hash(data: bytes) -> int:
    length = len(data)
    if length == 0:
        return 0

    hash_value = length & MASK32
    remainder = length & 3
    chunks = length >> 2
    offset = 0

    for _ in range(chunks):
        hash_value = (hash_value + (data[offset] | (data[offset + 1] << 8))) & MASK32
        mixed = (((data[offset + 2] | (data[offset + 3] << 8)) << 11) ^ hash_value) & MASK32
        hash_value = ((hash_value << 16) ^ mixed) & MASK32
        hash_value = (hash_value + (hash_value >> 11)) & MASK32
        offset += 4

    if remainder == 3:
        hash_value = (hash_value + (data[offset] | (data[offset + 1] << 8))) & MASK32
        hash_value = (hash_value ^ (hash_value << 16)) & MASK32
        hash_value = (hash_value ^ ((to_signed_byte(data[offset + 2]) << 18) & MASK32)) & MASK32
        hash_value = (hash_value + (hash_value >> 11)) & MASK32
    elif remainder == 2:
        hash_value = (hash_value + (data[offset] | (data[offset + 1] << 8))) & MASK32
        hash_value = (hash_value ^ (hash_value << 11)) & MASK32
        hash_value = (hash_value + (hash_value >> 17)) & MASK32
    elif remainder == 1:
        hash_value = (hash_value + to_signed_byte(data[offset])) & MASK32
        hash_value = (hash_value ^ (hash_value << 10)) & MASK32
        hash_value = (hash_value + (hash_value >> 1)) & MASK32

    hash_value = (hash_value ^ (hash_value << 3)) & MASK32
    hash_value = (hash_value + (hash_value >> 5)) & MASK32
    hash_value = (hash_value ^ (hash_value << 4)) & MASK32
    hash_value = (hash_value + (hash_value >> 17)) & MASK32
    hash_value = (hash_value ^ (hash_value << 25)) & MASK32
    hash_value = (hash_value + (hash_value >> 6)) & MASK32
    return hash_value


def unescape_po(text: str) -> str:
    replacements = {
        "n": "\n",
        "r": "\r",
        "t": "\t",
        "\\": "\\",
        '"': '"',
    }
    return re.sub(r'\\([nrt\\"])', lambda match: replacements[match.group(1)], text)


def parse_po(po_path: str) -> list[tuple[bytes, bytes]]:
    entries: list[tuple[bytes, bytes]] = []
    current_msgid: str | None = None
    current_msgstr: str | None = None
    mode: str | None = None

    def flush_entry() -> None:
        if current_msgid and current_msgstr:
            entries.append((current_msgid.encode("utf-8"), current_msgstr.encode("utf-8")))

    with open(po_path, "r", encoding="utf-8") as po_file:
        for raw_line in po_file:
            line = raw_line.strip()
            if not line or line.startswith("#"):
                continue
            if line.startswith("msgid "):
                flush_entry()
                match = re.match(r'^msgid\s+"(.*)"$', line)
                current_msgid = unescape_po(match.group(1)) if match else ""
                current_msgstr = None
                mode = "id"
            elif line.startswith("msgstr "):
                match = re.match(r'^msgstr\s+"(.*)"$', line)
                current_msgstr = unescape_po(match.group(1)) if match else ""
                mode = "str"
            elif line.startswith('"') and line.endswith('"'):
                part = unescape_po(line[1:-1])
                if mode == "id" and current_msgid is not None:
                    current_msgid += part
                elif mode == "str" and current_msgstr is not None:
                    current_msgstr += part

    flush_entry()
    return entries


def build_lmo(entries: list[tuple[bytes, bytes]], output_path: str) -> None:
    payload = bytearray()
    index: list[tuple[int, int, int, int]] = []

    for key_bytes, value_bytes in entries:
        key_id = sfh_hash(key_bytes)
        value_id = sfh_hash(value_bytes)
        offset = len(payload)
        length = len(value_bytes)

        payload.extend(value_bytes)
        padding = (4 - (length % 4)) % 4
        if padding:
            payload.extend(b"\x00" * padding)

        index.append((key_id, value_id, offset, length))

    index.sort(key=lambda item: item[0])
    index_offset = len(payload)

    with open(output_path, "wb") as output_file:
        output_file.write(payload)
        for key_id, value_id, offset, length in index:
            output_file.write(struct.pack(">IIII", key_id, value_id, offset, length))
        output_file.write(struct.pack(">I", index_offset))


def main() -> int:
    if len(sys.argv) != 3:
        sys.stderr.write("Usage: po2lmo.py <input.po> <output.lmo>\n")
        return 1
    entries = parse_po(sys.argv[1])
    build_lmo(entries, sys.argv[2])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
