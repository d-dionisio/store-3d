# Firewall policy template — not applied

Apply equivalent rules in the cloud security group and the host firewall only
after confirming provider syntax and preserving an administrative recovery path.
This is a policy specification, not a safe-to-pipe firewall script.

## Inbound

| Protocol/port | Source | Action | Purpose |
|---|---|---|---|
| TCP/443 | Internet IPv4 (and IPv6 only if equivalently configured) | Allow | HTTPS callback on dedicated VM |
| TCP/22 | Operator's fixed management CIDR or VPN CIDR only | Allow | VM administration |
| TCP/80 | Any | Deny | No HTTP listener; certificate issuance planned via DNS-01 |
| TCP/8090, TCP/8091 | Any | Deny | Observer listeners are loopback-only |
| All other inbound | Any | Deny | Default deny |

Do not use `0.0.0.0/0` for SSH. Do not add a AAAA record unless IPv6 listener,
host firewall and provider security group are all verified. If an upstream load
balancer is introduced, this policy and Nginx client-IP/rate-limit assumptions
must be redesigned; never trust forwarded IP headers by default.

## Outbound

Allow only the VM's operational requirements: DNS/NTP, OS security updates and
the approved DNS-01 certificate renewal API. The observer service itself is
restricted by its systemd unit to loopback traffic and cannot connect to the
Internet or Mercado Pago. No database access is needed.

## Validation before any future public rule

- Review effective rules in both provider and host firewall; neither may expose
  ports 80, 8090 or 8091.
- Confirm Nginx is the only public listener on TCP/443.
- Confirm observer sockets bind to `127.0.0.1:8090` and `127.0.0.1:8091`.
- Confirm SSH remains reachable from the approved management path before
  applying a default-deny host policy.
- Record who approved the change, its start/end window, and rollback procedure.
