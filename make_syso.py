#!/usr/bin/env python3
"""Make rsrc_windows_amd64.syso: the program's Windows resources as a linkable object.

Go links any *.syso next to the package into the exe. This one carries
  - the manifest (app.manifest, type 24): the exe runs as the player who starts it (never asks for administrator rights)
    and uses the themed Windows controls;
  - the version information (type 16): what the file's Properties show, product "The Isle Dual Install For Legacy and Evrima",
    its version (the `version` constant in main.go), the original file name and the licence line; no personal name;
  - the icon (dualinstall.ico, types 3 and 14).
A file with no version information is one of the small signs malware shares.
Pure Python, no tools needed, and the same inputs always give the same bytes (the build stays reproducible).

  python make_syso.py          write rsrc_windows_amd64.syso (run it in this folder)
  python make_syso.py --check  exit 1 when the file here is not what the manifest, main.go and the icon give
"""
import re
import struct
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = HERE / "app.manifest"
CONFIG = HERE / "main.go"
ICON = HERE / "dualinstall.ico"
OUT = HERE / "rsrc_windows_amd64.syso"

RT_ICON, RT_GROUP_ICON, RT_VERSION, RT_MANIFEST = 3, 14, 16, 24
LANG_NEUTRAL, LANG_EN_US, CP_UNICODE = 0, 0x0409, 0x04B0


def version_of(config_go: str) -> str:
    m = re.search(r'^\s*(?:const\s+)?version\s*=\s*"(\d+(?:\.\d+){0,3})"', config_go, re.M)
    if not m:
        raise SystemExit(f"[FAIL] no version = \"N.N.N\" in {CONFIG.name}")
    return m.group(1)


def _node(key: str, value: bytes = b"", text: bool = False, children=()) -> bytes:
    """One block of a version resource: length, value length (characters for text, bytes otherwise), type, key, the value
    and the children, each started on a 4-byte boundary."""
    out = bytearray(struct.pack("<HHH", 0, 0, 1 if text else 0)) + (key + "\0").encode("utf-16-le")
    out += b"\0" * (-len(out) % 4)
    out += value
    for child in children:
        out += b"\0" * (-len(out) % 4)
        out += child
    struct.pack_into("<HH", out, 0, len(out), len(value) // 2 if text else len(value))
    return bytes(out)


def version_info(version: str) -> bytes:
    parts = [int(p) for p in version.split(".")] + [0, 0, 0]
    ms, ls = (parts[0] << 16) | parts[1], (parts[2] << 16) | parts[3]
    fixed = struct.pack("<13I", 0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3F, 0, 0x00040004, 1, 0, 0, 0)
    strings = [("CompanyName", "dinocalls"),
               ("FileDescription", "The Isle Dual Install For Legacy and Evrima"),
               ("FileVersion", version),
               ("InternalName", "The Isle Dual Install"),
               ("LegalCopyright", "Copyright (c) 2026 dinocalls contributors. MIT License."),
               ("OriginalFilename", "The Isle Dual Install.exe"),
               ("ProductName", "The Isle Dual Install For Legacy and Evrima"),
               ("ProductVersion", version),
               ("Comments", "Fan-made. Not affiliated with Afterthought LLC, the developers of The Isle. Free and open source: README.md.")]
    table = _node(f"{LANG_EN_US:04X}{CP_UNICODE:04X}", text=True,
                  children=[_node(k, (v + "\0").encode("utf-16-le"), text=True) for k, v in strings])
    return _node("VS_VERSION_INFO", fixed, children=[
        _node("StringFileInfo", text=True, children=[table]),
        _node("VarFileInfo", text=True, children=[_node("Translation", struct.pack("<HH", LANG_EN_US, CP_UNICODE))])])


def icon_resources(ico: bytes) -> list:
    """[(type, id, lang, bytes)]: each picture of an .ico file as an RT_ICON, and the list of them as RT_GROUP_ICON 1."""
    _, kind, n = struct.unpack_from("<HHH", ico, 0)
    if kind != 1 or not 0 < n < 64:
        raise SystemExit(f"[FAIL] {ICON.name} is not an icon file")
    out, group = [], struct.pack("<HHH", 0, 1, n)
    for i in range(n):
        w, h, colours, _, planes, bits, size, off = struct.unpack_from("<BBBBHHII", ico, 6 + 16 * i)
        out.append((RT_ICON, i + 1, LANG_NEUTRAL, ico[off:off + size]))
        group += struct.pack("<BBBBHHIH", w, h, colours, 0, planes, bits, size, i + 1)
    return out + [(RT_GROUP_ICON, 1, LANG_NEUTRAL, group)]


def build(resources: list) -> bytes:
    """A COFF object with one .rsrc section: the resource directory (type -> id -> language), the data entries and the
    data. Each data entry's OffsetToData is an address in the final exe, so each gets a relocation (ADDR32NB against the
    section)."""
    resources = sorted(resources, key=lambda r: (r[0], r[1]))
    types = sorted({r[0] for r in resources})

    def table_size(n):
        return 16 + 8 * n
    # layout: the root table, one table per type, one per (type, id), then the data entries, then the data
    off = table_size(len(types))
    type_off, name_off = {}, {}
    for t in types:
        type_off[t] = off
        off += table_size(sum(1 for r in resources if r[0] == t))
    for r in resources:
        name_off[(r[0], r[1])] = off
        off += table_size(1)
    entry_off = {}
    for r in resources:
        entry_off[(r[0], r[1])] = off
        off += 16
    data_off = {}
    for r in resources:
        off += -off % 8
        data_off[(r[0], r[1])] = off
        off += len(r[3])

    def table(entries):   # [(id, offset, is a table)]
        return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, len(entries)) + b"".join(
            struct.pack("<II", i, o | (0x80000000 if sub else 0)) for i, o, sub in entries)
    raw = bytearray(table([(t, type_off[t], True) for t in types]))
    for t in types:
        raw += table([(r[1], name_off[(r[0], r[1])], True) for r in resources if r[0] == t])
    for r in resources:
        raw += table([(r[2], entry_off[(r[0], r[1])], False)])
    relocs = []
    for r in resources:
        relocs.append(len(raw))                                    # the OffsetToData field
        raw += struct.pack("<IIII", data_off[(r[0], r[1])], len(r[3]), 0, 0)
    for r in resources:
        raw += b"\0" * (data_off[(r[0], r[1])] - len(raw))
        raw += r[3]
    raw += b"\0" * (-len(raw) % 8)

    header_size = 20 + 40
    raw_ptr = header_size
    reloc_ptr = raw_ptr + len(raw)
    sym_ptr = reloc_ptr + 10 * len(relocs)
    file_header = struct.pack("<HHIIIHH", 0x8664, 1, 0, sym_ptr, 1, 0, 0)
    section = struct.pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(raw), raw_ptr, reloc_ptr, 0, len(relocs), 0, 0x40000040)
    reloc = b"".join(struct.pack("<IIH", at, 0, 3) for at in relocs)   # IMAGE_REL_AMD64_ADDR32NB against symbol 0
    symbol = struct.pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 0)          # static symbol at the start of section 1
    strtab = struct.pack("<I", 4)
    return file_header + section + bytes(raw) + reloc + symbol + strtab


def wanted() -> bytes:
    return build([(RT_MANIFEST, 1, LANG_NEUTRAL, MANIFEST.read_bytes()),
                  (RT_VERSION, 1, LANG_EN_US, version_info(version_of(CONFIG.read_text(encoding="utf-8"))))]
                 + icon_resources(ICON.read_bytes()))


def manifest_matches(version: str) -> bool:
    """The manifest's own version (four numbers) must be main.go's version too."""
    m = re.search(r'<assemblyIdentity[^>]*\sversion="([\d.]+)"', MANIFEST.read_text(encoding="utf-8"))
    four = ".".join((version.split(".") + ["0", "0", "0"])[:4])
    return bool(m) and m.group(1) == four


def main() -> int:
    version = version_of(CONFIG.read_text(encoding="utf-8"))
    if not manifest_matches(version):
        print(f"[FAIL] the version in {MANIFEST.name} is not {CONFIG.name}'s version {version}: change it in {MANIFEST.name}")
        return 1
    want = wanted()
    if "--check" in sys.argv:
        have = OUT.read_bytes() if OUT.exists() else b""
        if have != want:
            print(f"[FAIL] {OUT.name} is not what {MANIFEST.name}, {CONFIG.name}'s version and {ICON.name} give: python make_syso.py")
            return 1
        print(f"[OK] {OUT.name} matches {MANIFEST.name}, the version in {CONFIG.name} and {ICON.name}")
        return 0
    OUT.write_bytes(want)
    print(f"wrote {OUT} ({len(want)} bytes)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
