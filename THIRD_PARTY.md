# Code from other people

| What | Used for | License |
| :-- | :-- | :-- |
| [sigbit/mcp-auth-proxy](https://github.com/sigbit/mcp-auth-proxy) v2.10.1 | `mcp-gate`, the login page in front of every connector. Changed: how long a login stays valid is your choice (default 3 years instead of 24 hours). | MIT |
| [Tailscale](https://github.com/tailscale/tailscale) (`tsnet`) | `mcp-funnel`, puts the login page on the internet with Tailscale Funnel | BSD-3-Clause |

Both are downloaded and built by the GitHub Action when a release is made.
