# A second machine for the k3s check: Ubuntu with systemd, joined as a server is.
FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends \
      systemd systemd-sysv dbus curl ca-certificates iproute2 iptables python3 kmod sudo openssl procps && \
    systemctl mask systemd-resolved systemd-udevd systemd-modules-load getty.target
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
