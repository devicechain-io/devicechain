#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""A second address for the cluster's new front end (hack/gateway-handoff-rig.sh).

On a kind cluster, ingress-nginx holds the node's ports 80 and 443 (reached at 127.0.0.1) and Traefik is
reachable only on its NodePorts, so a host name cannot be pointed at "Traefik's address": an address has
no port. This forwards <listen-ip>:80 and :443 to <node-ip>:<nodeport>, which gives Traefik an address of
its own that a host name CAN be moved to, as it would be on a cluster where Traefik has a load balancer.

    gateway-handoff-fwd.py LISTEN_IP NODE_IP HTTP_NODEPORT HTTPS_NODEPORT

It is a plain TCP relay: TLS is not terminated here, so the certificate a client sees is Traefik's.
"""
import socket
import sys
import threading


def pipe(a, b):
    try:
        while True:
            d = a.recv(65536)
            if not d:
                break
            b.sendall(d)
    except OSError:
        pass
    finally:
        for s in (a, b):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            s.close()


def serve(listen_ip, port, dest):
    srv = socket.socket()
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind((listen_ip, port))
    srv.listen(256)
    while True:
        c, _ = srv.accept()
        try:
            u = socket.create_connection(dest, 5)
        except OSError:
            c.close()
            continue
        threading.Thread(target=pipe, args=(c, u), daemon=True).start()
        threading.Thread(target=pipe, args=(u, c), daemon=True).start()


def main():
    listen_ip, node_ip, http_np, https_np = sys.argv[1:5]
    for port, np in ((80, int(http_np)), (443, int(https_np))):
        threading.Thread(target=serve, args=(listen_ip, port, (node_ip, np)), daemon=True).start()
    threading.Event().wait()


if __name__ == "__main__":
    main()
