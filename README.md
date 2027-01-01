<div align="center">

<h1>🚧 Patrolon Docker Proxy</h1>

<h3>Your infrastructure. Always on patrol.</h3>

<p><b>The Docker socket, narrowed to exactly what monitoring needs.</b></p>

<p>
  <a href="https://github.com/patrolon/patrolon-dockerproxy/actions/workflows/ci.yml"><img src="https://github.com/patrolon/patrolon-dockerproxy/actions/workflows/ci.yml/badge.svg" alt="CI status"></a>
  <img src="https://img.shields.io/badge/license-AGPL_3.0_or_later-3DD6A3?style=for-the-badge" alt="license AGPL 3.0 or later">
  <img src="https://img.shields.io/badge/Go-1.27.5-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27.5">
  <img src="https://img.shields.io/badge/Docker-ready-2496ED?style=for-the-badge&logo=docker&logoColor=white" alt="Docker">
  <img src="https://img.shields.io/badge/arch-amd64_|_arm64-555555?style=for-the-badge&logo=linux&logoColor=white" alt="arch amd64 | arm64">
</p>

<p>
  <a href="https://patrolon.dev/docs"><img src="https://img.shields.io/badge/📖_Read_the_documentation-patrolon.dev%2Fdocs-3DD6A3?style=for-the-badge&labelColor=0d1117" height="48" alt="Read the documentation at patrolon.dev/docs"></a>
</p>

<p>
  <a href="https://github.com/patrolon/patrolon-core">🧠 Core</a> ·
  <a href="https://github.com/patrolon/patrolon-admin">🖥️ Admin</a> ·
  <a href="https://github.com/patrolon/patrolon-agent-linux">🐧 Agent</a> ·
  <b>🚧 Docker proxy</b> ·
  <a href="https://github.com/patrolon/patrolon-protocol">📜 Protocol</a>
</p>

</div>

A small, read only proxy for the Docker Engine API. It is the only process of a
[Patrolon](https://github.com/patrolon) agent host that holds the Docker socket.

## ✨ Highlights

| Feature | What you get |
|---|---|
| 🔒 **Fixed allow list** | `GET` and `HEAD` of a few endpoints; nothing can add more |
| 🧽 **Rebuilt answers** | Environment variables and command lines never leave |
| 🙈 **Your restrictions** | Disable endpoints, hide containers, limit requests, shut it all |
| 🧾 **Structured logs** | JSON, with refusals and a summary per minute |
| 📦 **Small** | Go standard library only, distroless, no network needed |

## 🧭 How it works

```mermaid
flowchart LR
    agent["agent<br/>user 64750"] -- "unix socket, group 65532" --> gate
    subgraph proxy["dockerproxy, user 65532, no network"]
        gate["Your restrictions"] --> list["Built in allow list"] --> clean["Response filter"]
    end
    clean -- "/var/run/docker.sock" --> daemon[("Docker daemon")]
```

## ❓ Why not just mount the socket read only

A read only mount does not make Docker read only. It stops a process from
replacing or deleting the socket file, not from sending requests over it, so
creating a container, and with it full control of the host, still works. Only
something that reads each request can refuse it.

## 📖 Documentation

Setup, configuration and everyday use live on the website.

| Guide | Inside |
|---|---|
| **[Docker integration](https://patrolon.dev/docs/en/integrations/docker.html)** | Setup, extra restrictions, logs and limits |
| **[Install with the agent](https://patrolon.dev/docs/en/install/agent.html)** | Agent and Docker proxy |
| **[Environment variables](https://patrolon.dev/docs/en/install/env.html#docker-proxy)** | Every setting |

## 🛡️ Security promise

* Anything outside the allow list is refused, including exec, logs, images, volumes and networks.
* No header or body from the client reaches the daemon.
* A restriction it does not understand stops the start instead of being ignored.
* Know the limit: whoever can open the proxy socket can use it, so share it only with the agent.

The full picture, limits included, is on the **[security page](https://patrolon.dev/docs/en/security.html)**.

<details>
<summary>🔏 <b>Verify the image</b></summary>
<br>

Image: `ghcr.io/patrolon/patrolon-dockerproxy`. Release images carry an SBOM and build provenance and are signed with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) (keyless).

```sh
cosign verify ghcr.io/patrolon/patrolon-dockerproxy:0.0.1 \
  --certificate-identity-regexp '^https://github\.com/patrolon/patrolon-dockerproxy/\.github/workflows/ci\.yml@refs/(heads/main|tags/v.+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

</details>

## 🧪 Development

`make dev` starts it. More in the **[development guide](https://patrolon.dev/docs/en/development.html)**.

## 🏷️ Releasing

Merge a pull request. When it changes what is shipped (`feat`, `fix`, `perf`,
`refactor`, `revert` or a dependency update), CI releases the next patch version
of the image and tags it.

## ⚖️ License

[GNU Affero General Public License v3.0 or later](LICENSE).

Copyright (C) 2026 Orkun KARAKUŞ

The "Patrolon" name and logo belong to Orkun KARAKUŞ. Derived products must use a different name and logo.

<div align="center">
<br>
<sub>🛡️ Patrolon by <a href="https://orkunkarakus.com">Orkun KARAKUŞ</a></sub>
</div>

## 👨‍💻 Author

<div align="center">

<a href="https://orkunkarakus.com">
  <img src="docs/images/author.svg" width="100%" alt="Designed and built by Orkun KARAKUŞ">
</a>

<p>
  <a href="https://orkunkarakus.com"><img src="https://img.shields.io/badge/🌍_orkunkarakus.com-3DD6A3?style=for-the-badge" alt="orkunkarakus.com"></a>
</p>

</div>
