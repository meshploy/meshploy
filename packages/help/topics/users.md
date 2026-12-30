---
id: users
title: Users & access
summary: Workspace members, their roles, and access granted per project or per resource.
pages: [users]
---

## Members and roles {#roles}

Everyone in a workspace is a **member** with a role:

- **Owner**: one per workspace, with every right, including over admins.
- **Admin**: manages the workspace: members, nodes, domains, integrations and every project, and sees everything running on the machines (Discovery). An admin can make a member an admin; only the owner can change another admin's role or remove them.
- **Member**: sees and changes only what they are granted. They also see the nodes and domains they deploy onto, without changing them.

People join by **invitation**, which an admin sends from this page. With **Email** set up under **Integrations**, Meshploy emails it to them and nobody else sees the link; without it, you copy the link and send it yourself. An invitation works for seven days, and **Send again** emails it once more. Someone new creates their account from the invitation's link; someone who already has an account here, such as a person who was removed and is invited back, signs in from the link and joins with it.

## Who can do what {#grid}

An agent has a role too, admin or member, and a connected app acts as whoever approved it, or as an agent. What each can do:

| Action | Owner | Admin | Member | Admin agent | Member agent | Connected app |
|---|---|---|---|---|---|---|
| See, deploy, create, change | yes | yes | if granted | yes | if granted | as who it acts as |
| Delete what holds no data | yes | yes | if granted | yes | if granted | as who it acts as |
| Erase data, or cut back backups, below production | yes | yes | if granted | yes | if granted | as who it acts as |
| Change a database's password or a model's key, below production | yes | yes | if granted | yes | if granted | as who it acts as |
| Open a service's terminal, or write to a database, below production | yes | yes | if granted | yes | if granted | no |
| Create a project, manage integrations | yes | yes | no | yes | no | as who it acts as |
| Add or remove a machine | yes | yes | no | yes | no | no |
| Join a computer to the network only | yes | yes | no | yes | no | as who it acts as |
| Erase data, write to a database, change its password or a model's key, cut back backups or open a service's terminal in production | confirms | confirms | if granted, confirms | no | no | no |
| Open a machine's terminal | confirms | confirms | no | no | no | no |
| Invite a member, give a member access, create an agent or its keys, open the network | yes | yes | no | no | no | no |
| Remove a member | confirms | confirms | no | no | no | no |
| Make an admin, or give an agent access | confirms | confirms | no | no | no | no |
| Remove an admin, delete the workspace | confirms | no | no | no | no | no |

**Confirms** means the person must [confirm it's them](#confirm). **If granted** takes the right on the project: **delete** to erase data, **update** for backups, terminals, writing to a database and changing its password or a model's key. Restoring the system database, turning the mesh policy on or off, migrating from another platform, upgrading k3s and turning its night patches on or off are the server's owner's alone, who confirms. A member can also leave, and add their own computer to a project they deploy in.

## Granting access {#grants}

A member's access is granted **per project** or **per resource** (a service, a stack, a job), each at a level: **view**, **deploy**, **create**, **update** or **delete**. A grant on a project covers all its environments, production and the levels below. A grant on one level, production included, covers that level only. **Production only** opens what is in production, but not the project itself: renaming or deleting it, adding a level, and setting up promotions or pull request previews take the grant on the project. Promoting into production takes access to the level below too. A member sees only the projects they were given; the overview and activity feed show nothing else. A member given only a service, a stack or a job sees its project too, and it opens showing just what they were given.

Volumes, variable groups and config files have no grants of their own: they follow the project. So do routes in the console; a grant on one route can be given only through the API.

An owner or admin changes grants from either side. Nothing changes until you **Save**.

- **From the person**: their page under **Users** has a table of every project. Tick an action on a project's row for all its environments, or open the project with its arrow to tick it on one level (production or another), service, database, stack or job. A ticked box is granted right there; a check without its box comes from the project or the level above, and is changed on that row. Ticking an action on a project, or on a level below production, replaces the same action granted on anything inside it, which added nothing: once saved, untick it later and nothing is left of that action there. Ticking it on production alone keeps what was granted on its services, stacks and jobs: untick production later and that is still given. A dash in the box means the action is granted on some of it only. An agent's page has [the same table](/concepts/agents#access).
- **From the resource**: the **Access** tab of a project, a service, a stack or a job lists who was granted something there. A project with levels lists **All environments** and **Production only** apart. What comes from the project above is locked. A name leads to that member's or agent's own page.

On the **Access** tab, **Give access** adds someone not listed yet, a member or an agent, with what you pick (**view** to begin with), and takes effect at once. On a service, a stack or a job, they need no grant on the project and get nothing else in it. On a project, it covers everything in it and its levels; on a level, or under **Production only**, that level alone. **From their machines**, on the same tab, also takes effect at once. Owners and admins are not offered: they already have access.

A grant can also come from somewhere other than these pages, shown as **via** its source: it is given and removed there.

## From their machines {#mesh}

A machine joined to the mesh belongs to the person who made its token, its **owner**, and acts as them. Once an admin **enforces** the mesh policy on the **Access** page, each machine reaches only what its owner may use:

- An owner's or admin's machine reaches every machine of the workspace.
- A member's machine reaches the ports of what they were granted, and the internal routes that lead to it. Any other internal route answers it with "Not shared with you".
- A database is not reached from a member's machine until someone switches **From their machines** on for that database; switching on its project or stack does not. Anything else is reached unless switched off.
- The cluster's own machines always reach each other, and a machine with no owner reaches only what a **network rule** opens to it.

Until the policy is enforced, every machine reaches every other, and the Access page shows what each one would reach.

The Access page's **Sessions** tab lists everything signed in as the workspace's people: browsers signed in to the console, CLIs, and AI assistants connected to act as them or as an agent. An admin can disconnect an assistant, and sign out a browser or a CLI, unless its person also belongs to another workspace, where it works for them too: then only they can.

Each person sees where they are signed in on their **Account** page, and can sign out any browser there, or every one but the current. Changing a password, or turning two-factor sign-in off, signs out every other browser and forgets the devices trusted to skip the two-factor code. Its rules say what each grant opens, the ports where it answers on the mesh and its internal routes, and an internal route's page lists who can open it.

If you lose a device you trusted, use **Forget trusted devices** on your **Account** page: each of them asks for a two-factor code at its next sign-in. If you lose your phone, sign in with a **recovery code**, then use a second one to turn two-factor off and set it up again on the new phone. Turning it on takes your password.

If someone lost both their phone and their recovery codes, open their page under **Users** and **Reset** their two-factor sign-in. The owner can do it for anyone else, an admin for a member, and it takes your own password and two-factor code, so your own account needs two-factor on. Check first that it is really them asking. Their password does not change: they sign in with it alone, then turn two-factor on again. They are signed out of the console everywhere, and channels that follow **Two-factor reset** are told. Someone who also belongs to another workspace, and the owner, are reset on the gateway: `sudo meshploy reset-2fa <email>`.

## Removing someone {#removing}

On a member's page under **Users**, **Remove** ends their access to the workspace: the owner removes anyone else, an admin removes a member, and anyone but the owner can **Leave the workspace** from their own **Account** page; the console then opens another of their workspaces, if they have one. The owner cannot be removed. They lose every project here and the grants they were given are deleted; their account and their other workspaces are kept, and inviting them back starts them with no grants. A terminal they already have open, on a node or in a service, stays open until it is closed.

Their AI assistants connected here are disconnected, whether they act as them or as an agent they chose. Their phones leave the network with them. Their other machines on the mesh, and the agent tokens they created, are listed for you to choose, all checked at first: a checked machine leaves the mesh within a minute, or once Headscale answers, and a TCP port forwarded to it is paused; a checked token stops working. A machine left unchecked, and any machine of the cluster, stays as the workspace's own, acting as no one, for an admin to give to someone else. It does not go back to them if they are invited again. An unchecked token carries on. Only owners and admins see agent tokens: a member who leaves is told that any they created keep working. An agent is not removed here but deleted on the **Connectors** page.

If they have the console open, it says **You no longer have access to** the workspace as soon as a page is refused or they come back to the tab, and offers their other ones to carry on in. If it was their last one, whether they were removed or left, they are signed out of the console and the CLI everywhere; signing in again, they are told they're not in any workspace, and to ask an admin for an invitation. Their **Account** page still opens.

Removing someone asks you to [confirm it's you](#confirm). From a terminal, `meshploy member remove` does the same, for yourself too.

## Confirming it's you {#confirm}

Some actions have a lasting impact, so the console asks you to **confirm it's you** first: with a code from your authenticator app if you use two-factor sign-in, or else with your password. It is never a choice between the two. Each confirmation is good for **15 minutes**, in that browser or that CLI. Signing in to the console counts as one, through a sign-in link too; approving a CLI login does not, nor does a console opened by an agent app through Meshploy Cloud. These ask:

- removing a member, or leaving;
- making someone an admin, adding one or inviting one;
- creating an admin agent, giving it a key, as preparing a [migration](/concepts/migration) does, or connecting an AI assistant as it;
- giving an agent access to anything;
- opening a terminal on a machine;
- deleting the workspace;
- turning the mesh policy on or off;
- upgrading [k3s](/concepts/nodes#k3s), or changing when the server takes its patches at night;
- removing a storage integration, where backups go, restoring the system backup, no longer making it or pausing it, or keeping its backups for fewer days;
- in **production** only: opening a service's terminal, wiping a database, writing to it from the Explorer, changing its password, changing the key of a model that runs as an API, restoring a backup over it, no longer backing up a database or a volume, pausing its backups or keeping them for fewer days, removing a workload that no service owns with its data, deleting a database, a volume or a project, and destroying a stack that holds a database, or with its volumes. In a level below, these go through without asking, and so does deleting the level itself.

If you use two-factor sign-in and lost your phone, sign out and in again with a recovery code: that counts as confirming. An account that signs in by a link only, with no password, confirms by opening the console from its link again, and does these in the console, not in the CLI.

In the CLI, `meshploy auth confirm` asks in the terminal. An agent and an AI assistant acting as you cannot confirm, so they are [refused these](/concepts/agents#confirm).

## Agents {#agents}

An **agent**, such as an AI assistant or a CI job, is a member that signs in with a token instead of a password, and is granted access the same way. See [Agents & MCP](/concepts/agents).

## Terms {#terms}

- **Admin** {#admin -> roles}: Manages the workspace and every project in it.
- **Member** {#member -> roles}: Sees and changes only what they were granted.
- **Machine owner** {#owner -> mesh}: The person a machine on the mesh acts as, who decides what it reaches.
- **Enforced** {#enforced -> mesh}: The mesh lets each machine reach only what its owner may use, internal routes included.
- **Grant** {#grant -> grants}: Access to a project or a resource at a level: view, deploy, create, update or delete.
- **Confirm it's you** {#reauth -> confirm}: Your authenticator code, or your password without two-factor, asked again before an action with a lasting impact. Good for 15 minutes.
