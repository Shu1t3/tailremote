"""Build the x64 MSI from an already verified Windows release directory."""
import argparse
import hashlib
from pathlib import Path
import re
import struct
import subprocess
import tempfile
import uuid
import xml.etree.ElementTree as ET

parser = argparse.ArgumentParser()
parser.add_argument("directory", type=Path)
parser.add_argument("version")
parser.add_argument("output", type=Path)
parser.add_argument("--updates", action="store_true", help="install the pinned release service")
args = parser.parse_args()
root = args.directory.resolve()
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", args.version) or any(
    int(n) > limit for n, limit in zip(args.version.split("."), (255, 255, 65535))
):
    parser.error("invalid MSI version")
for name in ("TailRemote.exe", "tailremote.com", "trbook.dll", "trbook-admin.exe", "trbook-settings.exe",
             "trbook-update.exe", "Web/index.html", "LICENSE"):
    if not (root / name).is_file():
        parser.error("missing " + name)

# GUI entry points must not allocate a console on the interactive desktop.
for name in ("TailRemote.exe", "trbook-settings.exe"):
    with (root / name).open("rb") as stream:
        stream.seek(0x3c)
        pe_offset, = struct.unpack("<I", stream.read(4))
        stream.seek(pe_offset + 24 + 68)  # PE signature, COFF header, Subsystem
        if stream.read(2) != b"\x02\x00":
            parser.error("expected Windows GUI subsystem: " + name)

def add(parent, kind, **values):
    return ET.SubElement(parent, kind, values)

def ident(prefix, value):
    return prefix + hashlib.sha256(value.lower().encode()).hexdigest()[:30]

upgrade = uuid.UUID("da874eb3-8db7-4293-95f5-24546b6827bf")
doc = ET.Element("Wix", xmlns="http://schemas.microsoft.com/wix/2006/wi")
product = add(doc, "Product", Id="*", UpgradeCode=str(upgrade).upper(), Name="TailRemote",
              Language="1033", Version=args.version, Manufacturer="Shu1t3")
add(product, "Package", InstallerVersion="500", Compressed="yes", InstallScope="perMachine")
add(product, "MajorUpgrade", DowngradeErrorMessage="A newer TailRemote is already installed.")
add(product, "Media", Id="1", Cabinet="tailremote.cab", EmbedCab="yes")
target = add(product, "Directory", Id="TARGETDIR", Name="SourceDir")
apps = add(target, "Directory", Id="ProgramFiles64Folder")
add(target, "Directory", Id="ProgramMenuFolder")
directories = {root: add(apps, "Directory", Id="INSTALLDIR", Name="TailRemote")}
feature = add(product, "Feature", Id="Host", Title="TailRemote", Level="1")
services = {"TailRemote.exe": ("TailRemote", "--service")}
if args.updates:
    services["trbook-update.exe"] = ("TailRemoteUpdate", "github")
files = []
for path in sorted(root.rglob("*")):
    rel = path.relative_to(root).as_posix()
    if path.is_symlink() or not re.fullmatch(r"[a-zA-Z0-9_./ -]+", rel):
        parser.error("invalid bundle path " + rel)
    parent = directories[path.parent]
    if path.is_dir():
        directories[path] = add(parent, "Directory", Id=ident("D", rel), Name=path.name)
        continue
    files.append(path)
    cid = ident("C", rel)
    comp = add(parent, "Component", Id=cid, Guid=str(uuid.uuid5(upgrade, rel.lower())), Win64="yes")
    file = add(comp, "File", Id=ident("F", rel), Source="payload/" + rel, Name=path.name, KeyPath="yes")
    add(feature, "ComponentRef", Id=cid)
    if rel == "TailRemote.exe":
        add(file, "Shortcut", Id="StartMenu", Directory="ProgramMenuFolder", Name="TailRemote",
            WorkingDirectory="INSTALLDIR", Advertise="yes")
    if rel in services:
        name, arguments = services[rel]
        add(comp, "ServiceInstall", Id=name + "Install", Name=name, DisplayName=name,
            Type="ownProcess", Start="auto", ErrorControl="normal", Arguments=arguments,
            Account="LocalSystem", Vital="yes")
        add(comp, "ServiceControl", Id=name + "Control", Name=name, Start="install",
            Stop="both", Remove="uninstall", Wait="yes")

dest = args.output.resolve()
dest.parent.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory() as tmp:
    work = Path(tmp)
    (work / "payload").symlink_to(root, target_is_directory=True)
    ET.ElementTree(doc).write(work / "setup.wxs", encoding="utf-8", xml_declaration=True)
    subprocess.run(["wixl", "-a", "x64", "-o", "host.msi", "setup.wxs"], cwd=work, check=True)
    # wixl schedules removal outside the rollback transaction by default.
    subprocess.run(["msibuild", "host.msi", "-q",
                    "UPDATE `InstallExecuteSequence` SET `Sequence`=1501 WHERE `Action`='RemoveExistingProducts'"],
                   cwd=work, check=True)
    # Type 18 + async/no-wait runs the installed GUI in the UI client after
    # ExecuteAction succeeds. No launch on /qn, repair or removal.
    host_id = ident("F", "TailRemote.exe")
    condition = "NOT Installed AND NOT REMOVE AND UILevel >= 4"
    subprocess.run(["msibuild", "host.msi", "-q",
                    "INSERT INTO `CustomAction` (`Action`, `Type`, `Source`, `Target`) "
                    f"VALUES ('LaunchTray', 210, '{host_id}', '--tray')",
                    "-q", "INSERT INTO `InstallUISequence` (`Action`, `Condition`, `Sequence`) "
                    f"VALUES ('LaunchTray', '{condition}', 1301)"], cwd=work, check=True)
    def table(name):
        return subprocess.check_output(["msiinfo", "export", "host.msi", name], cwd=work, text=True)
    for name in ("ServiceControl", "ServiceInstall"):
        rows = table(name).splitlines()[3:]
        if sorted(row.split("\t")[1] for row in rows) != sorted(x[0] for x in services.values()):
            raise RuntimeError("incorrect " + name)
    if "RemoveExistingProducts\t\t1501" not in table("InstallExecuteSequence") or "StartMenu" not in table("Shortcut"):
        raise RuntimeError("missing upgrade or shortcut")
    ui = table("InstallUISequence").splitlines()
    if ("ExecuteAction\t\t1300" not in ui or f"LaunchTray\t{condition}\t1301" not in ui or
            f"LaunchTray\t210\t{host_id}\t--tray" not in table("CustomAction") or
            "LaunchTray" in table("InstallExecuteSequence") or "--panel" in table("Shortcut")):
        raise RuntimeError("incorrect tray launch")
    subprocess.run(["msiextract", "-C", "probe", "host.msi"], cwd=work, check=True, stdout=subprocess.DEVNULL)
    extracted, = (work / "probe").rglob("TailRemote.exe")
    for path in files:
        if path.read_bytes() != (extracted.parent / path.relative_to(root)).read_bytes():
            raise RuntimeError("invalid MSI payload " + str(path))
    dest.write_bytes((work / "host.msi").read_bytes())
print(dest, len(files), "files verified")
