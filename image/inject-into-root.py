#!/usr/bin/env python3
"""把 Phase 4/5 文件注入既有 root 分区镜像（增量构建 0.5.0）。

全新构建走 build-disk-image.sh；本脚本用于在 0.4.0 root 镜像基础上
注入新 panel/netd/单元/bundle/注册表，避免重复 debootstrap 全量构建。
用法: inject-into-root.py <src-root.img> <dst-root.img> [--test-autologin]
--test-autologin 仅供虚拟机验收：串口 root 自动登录（测试镜像专用，
不得用于正式镜像）。
"""
import os
import shutil
import subprocess
import sys
import tempfile

BASE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

REGISTRY = """{
  "apps": [
    {
      "manifest": {
        "id": "moyeos-center",
        "name": "MoyeOS Center",
        "version": "0.5.0",
        "description": "MoyeOS 本地网络管理中心（独立窗口，预装）",
        "icon": "icon.png",
        "exec": "moyeos-center",
        "permissions": ["desktop", "network-admin"],
        "dependencies": []
      },
      "program_path": "/usr/local/bin/moyeos-center",
      "installed_at": "image-build",
      "preinstalled": true
    }
  ]
}
"""

NETD_JSON = """{
  "version": 1,
  "interfaces": [],
  "dhcp": { "enabled": false, "lease_seconds": 86400 },
  "dns": { "upstreams": [] },
  "nat_enabled": true,
  "firewall_enabled": true,
  "ipv6": { "enabled": false, "ra_enabled": false },
  "failover": { "enabled": false }
}
"""


def debugfs_cat(img, path):
    out = subprocess.run(["debugfs", "-R", f"cat {path}", img],
                         capture_output=True, text=True)
    return out.stdout


def main():
    src, dst = sys.argv[1], sys.argv[2]
    test_autologin = "--test-autologin" in sys.argv
    if os.path.exists(dst):
        os.remove(dst)
    subprocess.run(["cp", "--sparse=always", src, dst], check=True)

    tmp = tempfile.mkdtemp(prefix="moyeos-inject-")
    text_files = {}

    def text_file(name, content):
        p = os.path.join(tmp, name)
        with open(p, "w", encoding="utf-8") as f:
            f.write(content)
        return p

    os_release = debugfs_cat(dst, "/etc/os-release").replace("0.4.0", "0.5.0")
    grub_cfg = debugfs_cat(dst, "/boot/grub/grub.cfg").replace("0.4.0", "0.5.0")
    assert "0.5.0" in os_release and "0.5.0" in grub_cfg

    files = [  # (local, dest, mode)
        (f"{BASE}/dist/moyeos-panel", "/usr/local/bin/moyeos-panel", "0100755"),
        (f"{BASE}/dist/moyeos-netd", "/usr/local/sbin/moyeos-netd", "0100755"),
        (f"{BASE}/deploy/moyeos-netd.service", "/etc/systemd/system/moyeos-netd.service", "0100644"),
        (f"{BASE}/deploy/moyeos-dnsmasq.service", "/etc/systemd/system/moyeos-dnsmasq.service", "0100644"),
        (f"{BASE}/deploy/moyeos-nftables.service", "/etc/systemd/system/moyeos-nftables.service", "0100644"),
        (f"{BASE}/apps/moyeos-hello/manifest.json", "/usr/share/moyeos/bundles/moyeos-hello/manifest.json", "0100644"),
        (f"{BASE}/apps/moyeos-hello/moyeos-hello", "/usr/share/moyeos/bundles/moyeos-hello/moyeos-hello", "0100755"),
        (f"{BASE}/apps/moyeos-hello/icon.png", "/usr/share/moyeos/bundles/moyeos-hello/icon.png", "0100644"),
        (f"{BASE}/apps/moyeos-center/manifest.json", "/usr/share/moyeos/bundles/moyeos-center/manifest.json", "0100644"),
        (f"{BASE}/apps/moyeos-center/icon.png", "/usr/share/moyeos/bundles/moyeos-center/icon.png", "0100644"),
        # Phase 5 Manager bundles
        *[(f"{BASE}/apps/{a}/{f}", f"/usr/share/moyeos/bundles/{a}/{f}", m)
          for a in ("moyeos-mihomo-manager", "moyeos-docker-manager",
                    "moyeos-adguard-manager", "moyeos-wireguard-manager")
          for f, m in (("manifest.json", "0100644"), (a, "0100755"), ("icon.png", "0100644"))],
        # Phase 5 cores/tools (downloaded at build time, see phase4-5 report)
        (f"{BASE}/../cores/mihomo", "/usr/local/bin/mihomo", "0100755"),
        (f"{BASE}/../cores/AdGuardHome", "/usr/local/bin/AdGuardHome", "0100755"),
        (f"{BASE}/../cores/wg", "/usr/bin/wg", "0100755"),
        (f"{BASE}/../cores/wg-quick", "/usr/bin/wg-quick", "0100755"),
        (f"{BASE}/../cores/traceroute", "/usr/bin/traceroute", "0100755"),
        (text_file("registry.json", REGISTRY), "/var/lib/moyeos/apps/registry.json", "0100644"),
        (text_file("netd.json", NETD_JSON), "/etc/moyeos/netd.json", "0100644"),
        (text_file("os-release", os_release), "/etc/os-release", "0100644"),
        (text_file("grub.cfg", grub_cfg), "/boot/grub/grub.cfg", "0100644"),
    ]
    dirs = [
        "/usr/share/moyeos", "/usr/share/moyeos/bundles",
        "/usr/share/moyeos/bundles/moyeos-hello",
        "/usr/share/moyeos/bundles/moyeos-center",
        "/var/lib/moyeos/apps", "/etc/moyeos/apps",
        "/etc/moyeos/apps/moyeos-center",
        "/var/lib/moyeos/apps/moyeos-center",
        "/var/log/moyeos", "/var/log/moyeos/apps",
        "/var/log/moyeos/apps/moyeos-center",
        "/etc/systemd/network", "/etc/NetworkManager/conf.d", "/etc/wireguard",
        *[(f"/usr/share/moyeos/bundles/{a}") for a in
          ("moyeos-mihomo-manager", "moyeos-docker-manager",
           "moyeos-adguard-manager", "moyeos-wireguard-manager")],
        "/etc/systemd/resolved.conf.d",
    ]
    symlinks = [  # (target, link)
        ("/lib/systemd/system/systemd-networkd.service",
         "/etc/systemd/system/multi-user.target.wants/systemd-networkd.service"),
        ("/etc/systemd/system/moyeos-dnsmasq.service",
         "/etc/systemd/system/multi-user.target.wants/moyeos-dnsmasq.service"),
        ("/etc/systemd/system/moyeos-nftables.service",
         "/etc/systemd/system/multi-user.target.wants/moyeos-nftables.service"),
    ]
    if test_autologin:
        dirs += ["/etc/systemd/system/serial-getty@ttyS0.service.d",
                 "/etc/systemd/system/getty.target.wants"]
        files.append((text_file("autologin.conf",
                                "[Service]\nExecStart=\nExecStart=-/sbin/agetty --autologin root --keep-baud 115200,57600,38400,9600 %I $TERM\n"),
                      "/etc/systemd/system/serial-getty@ttyS0.service.d/autologin.conf", "0100644"))
        symlinks.append(("/lib/systemd/system/serial-getty@.service",
                         "/etc/systemd/system/getty.target.wants/serial-getty@ttyS0.service"))

    cmds = []
    for d in dirs:
        cmds.append(f"mkdir {d}")
    for local, dest, mode in files:
        assert os.path.exists(local), local
        cmds.append(f"rm {dest}")
        cmds.append(f"write {local} {dest}")
        cmds.append(f"sif {dest} mode {mode}")
        cmds.append(f"sif {dest} uid 0")
        cmds.append(f"sif {dest} gid 0")
    for target, link in symlinks:
        cmds.append(f"rm {link}")
        cmds.append(f"symlink {target} {link}")
    cmd_file = os.path.join(tmp, "debugfs.cmds")
    with open(cmd_file, "w") as f:
        f.write("\n".join(cmds) + "\n")
    out = subprocess.run(["debugfs", "-w", "-f", cmd_file, dst],
                         capture_output=True, text=True)
    print(out.stdout[-2000:])
    print(out.stderr[-2000:], file=sys.stderr)
    # 校验关键文件存在
    for _, dest, _ in files:
        r = subprocess.run(["debugfs", "-R", f"stat {dest}", dst],
                           capture_output=True, text=True)
        assert "Inode:" in r.stdout, f"missing after inject: {dest}\n{r.stdout}{r.stderr}"
    shutil.rmtree(tmp)
    print(f"injected ok -> {dst} (test_autologin={test_autologin})")


if __name__ == "__main__":
    main()
