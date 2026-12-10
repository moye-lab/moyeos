#!/bin/sh
# MoyeOS xrdp session: separate runtime dir + D-Bus session so the RDP
# XFCE session can coexist with the local lightdm session of the same
# user (shared /run/user/<uid>/bus made the second xfce4-session die).
export XDG_RUNTIME_DIR="/run/user/$(id -u)/xrdp"
mkdir -p "$XDG_RUNTIME_DIR"
chmod 700 "$XDG_RUNTIME_DIR"
unset SESSION_MANAGER DBUS_SESSION_BUS_ADDRESS
exec dbus-run-session -- startxfce4
