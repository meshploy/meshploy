---
id: nodes
title: Nodes & the mesh
summary: The gateway and worker nodes, the private mesh that connects them, what each node runs, and how a machine joins.
pages: [nodes]
---

## The gateway and workers {#nodes}

The **gateway** is the one machine facing the internet. It runs the control plane, the console and API, and the edge that serves your routes. Every other node is a **worker**: it has no public ports at all, and everything reaches it over the mesh.

## The mesh {#mesh}

Nodes are joined by a private **WireGuard mesh**. Each node gets a mesh address, and all traffic between nodes, and from the gateway to your services, travels over it encrypted. That is why a worker can run anywhere, a home server or another cloud, with nothing exposed.

## What a node runs {#roles}

A node's role decides what is scheduled on it:

- **Workloads and builds**: services, and image builds. The default.
- **Workloads**: services only.
- **Builds**: image builds only; services are kept off it.
- **Mesh only**: on the mesh, not in the cluster. Nothing is scheduled on it, and routes can reach its ports. A Mac, a Windows machine or a phone joins this way.

The gateway is a build node too unless you turn **Act as build node** off.

A build runs privileged, so anyone who can deploy from Git can reach the machine it runs on. With one server the gateway has to build; once another node can, the overview suggests turning **Act as build node** off, so builds stay away from the machine holding the control plane and the database.

## Adding a node {#joining}

**Add node** gives a one-line install command with a token in it. A **registration token** can be used again for many machines; a **provisioning token** works once. Mac and Windows machines have their own join scripts and join as mesh-only nodes.

A machine that joins by itself with a token, a server or someone's laptop, is marked **New** until an admin has looked at it. The overview asks admins to check it, and the workspace's notification channels hear **Machine joined**. On the node's page, **Looks right** clears it; if it is not a machine you expect, remove it.

A node that stops reporting is marked **offline** after a short while. After a few minutes more, the cluster moves its services to other nodes that can take them.

## Adding a phone {#phone}

An Android phone or an iPhone joins with Tailscale's app, to reach your internal addresses from it. No key passes between the admin and the phone:

1. An admin opens **Add a node** on the **Mesh** page, chooses **Mesh only**, then **Phone**, and picks the person. That lets them add one phone, within a day.
2. The admin sends the link, or shows its QR code. It holds no secret, and opens the steps on the phone.
3. The person pastes the server's address in Tailscale's app. Their browser opens on the console, they sign in, and confirm. The phone is on the network, as theirs.

Choosing the same person again before they have added it gives them another day, not a second phone. Someone removed from the organisation takes their phone off the network within a minute; whoever removes them chooses which of their computers leave too. See [Removing someone](/concepts/users#removing). A phone going offline raises no alert, and it reports no metrics. What it may reach is what its owner's machines may reach, once the mesh policy is enforced on the **Access** page; until then it reaches every machine on the mesh.

Confirm only when Tailscale's app has just brought you to the page. If someone sent you a link to it with a key, it would add their device as yours.

## A Tailscale of your own {#own-tailscale}

Meshploy's mesh runs on a Tailscale of its own: the service `meshploy-tailscaled`, on the interface `meshploy0`. A machine can keep its own Tailscale on `tailscale0` beside it, installed before Meshploy or after, on its own tailnet, and the two do not touch each other's routes, firewall or DNS. The `tailscale` command stays yours; Meshploy's mesh answers to `meshploy mesh`, as in `meshploy mesh status`.

If your own Tailscale restarts, Meshploy's mesh can pause for about a second while it puts its firewall rule back in front. A machine that joined before Meshploy had its own mesh stays on `tailscale0`.

Mac and Windows machines and phones join with the ordinary Tailscale app.

## Relays {#relays}

Two machines on the mesh usually reach each other directly. When a firewall or a home router stops that, their traffic goes through a **relay** instead. A relay only passes on traffic WireGuard has already encrypted, so it cannot read it. What the choice decides is whose servers it crosses, and how near they are.

The Mesh page says which relays this install uses. The server's operator chooses them with `MESH_RELAY` in the gateway's `.env`, then runs `sudo meshploy domain apply`. The Mesh page shows the new choice once the API has restarted.

- **Tailscale's** (`MESH_RELAY` empty, the default). Tailscale's public relays, run around the world.
- **This gateway, then Tailscale's** (`own`). The gateway relays for the machines on its own mesh and no others. Tailscale's relays stay as a fallback.
- **This gateway only** (`own-only`). Nothing is relayed anywhere else.

The gateway's relay is served on the same name and port as the mesh's control server, so it needs no new name or certificate. It also answers on UDP port 3478, which helps machines find a direct path, so that port has to be open on the gateway's firewall. An install on a local network with no domain always relays through itself, on its local address.

## Upgrading Kubernetes {#k3s}

Your apps run on **k3s**, a small Kubernetes installed on the gateway and every machine of the cluster. Meshploy offers a new k3s release only once it has passed a full trial: apps, builds, databases, backups and a second machine, before and after the upgrade.

The server's owner upgrades it from Settings, or with `sudo meshploy k3s upgrade` on the gateway. The gateway goes first, then each machine, one by one. Apps keep running. For those few minutes the console refuses changes, a deployment asked for by hand and a query in a database's **Explorer** included; a push received meanwhile deploys by itself once it is over, the newest one alone when there were several. Scheduled jobs still start on time. An upgrade that started cannot be cancelled: it ends, or goes back by itself.

If the gateway, a machine or an app does not come back as it was, the whole cluster returns to the release it had, and the notification channels listening for it hear **k3s upgrade failed**. When something could not go back, `sudo meshploy k3s rollback` on the gateway tries again once the cause is fixed, and no other upgrade starts before. When the gateway itself did not go back from a new Kubernetes minor, changes are refused until it has, since going back restores the cluster's database; pushes wait, and backups go on.

Two things can keep it from finishing. A build still running: cancel it in the console or, while changes are refused, wait for its end, an hour at most. A machine that is gone for good: remove it from the cluster in the console, once the gateway is back, then run the command again.

A machine that was off is upgraded by itself once it is back, as long as the updater is on; changes wait for those few minutes too.

**Take patches at night** lets the gateway take validated patches by itself, at the hour you choose on its clock. While something is being deployed, built or backed up it tries again until that hour is over, then the next night, and it does not retry a release that failed here. The first night it cannot start, the same notification says so. A new Kubernetes minor (1.37 to 1.38) always waits for you.

k3s moves one Kubernetes minor at a time, so a server further behind than that from every validated release is **too old to be upgraded** from here. Bring it closer by hand first, one minor at a time, as [k3s's documentation](https://docs.k3s.io/upgrades/manual) says; the console offers the rest.

Some releases need a machine restarted to finish. Meshploy says which, and restarts nothing itself.

## Metrics history {#metrics-history}

Meshploy reads every online node and every running service once a minute and keeps what it reads, so a node's page and a service's overview can show the last hour, day or week, not only this moment. A node's history is its CPU, memory, disk and network; a service's is its CPU, memory, running pods and restarts, summed over its pods.

Readings are kept as they are for a day. After that each five minutes becomes one point, the average with the highest CPU and memory kept beside it, so a short spike still shows. How long they are kept at all is **Keep metrics for** in Settings, Monitoring: 1, 3, 7, 14 or 30 days, 7 unless you change it. Lowering it frees the space within the hour. Windows nodes and phones report no metrics, so they have no history.

## Terms {#terms}

- **Gateway** {#gateway -> nodes}: The one machine facing the internet: the control plane, the console and API, and the edge.
- **Mesh address** {#mesh-address -> mesh}: A node's address on the private WireGuard mesh, which all traffic between nodes uses.
- **Build node** {#build-node -> roles}: A node that runs image builds.
- **Mesh-only** {#mesh-only -> roles}: On the mesh but not in the cluster: nothing is scheduled on it, and routes can reach its ports.
- **Keep metrics for** {#metric-retention -> metrics-history}: How many days node and service readings are stored, from 1 to 30.
- **New** {#new-node -> joining}: A machine that joined by itself with a token and that no admin has looked at yet.
- **Take patches at night** {#k3s-auto -> k3s}: The gateway upgrades k3s by itself, for validated patches only.
- **Relay** {#relay -> relays}: A server that passes on encrypted traffic between two machines that cannot reach each other directly.
- **Provisioning token** {#provisioning-token -> joining}: A join token that works once. A registration token can be used again.
