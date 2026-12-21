---
id: users
title: Users & access
summary: Workspace members, their roles, and access granted per project or per resource.
pages: [users]
---

## Members and roles {#roles}

Everyone in a workspace is a **member** with a role:

- **Owner**: one per workspace, with every right, including over admins.
- **Admin**: manages the workspace: members, nodes, domains, integrations and every project, and sees everything running on the machines (Discovery). An admin who is a person can make a member an admin, an agent cannot; only the owner can change another admin's role or remove them.
- **Member**: sees and changes only what they are granted. They also see the nodes and domains they deploy onto, without changing them.

People join by **invitation**, which an admin sends from this page. With **Email** set up under **Integrations**, Meshploy emails it to them and nobody else sees the link; without it, you copy the link and send it yourself. An invitation works for seven days, and **Send again** emails it once more. Someone new creates their account from the invitation's link; someone who already has an account here, such as a person who was removed and is invited back, signs in from the link and joins with it.

## Granting access {#grants}

A member's access is granted **per project** or **per resource** (a service, a stack, a job), each at a level: **view**, **deploy**, **create**, **update** or **delete**. A grant on a project covers its environment levels too. A member sees only the projects they were given; the overview and activity feed show nothing else. A member given only a service, a stack or a job sees its project too, and it opens showing just what they were given. On their page, an action granted on some of a project's resources and not the whole project shows as an outlined pill; clicking it grants the whole project. A grant can also come from somewhere other than this page, shown as **via** its source with a lock: it is given and removed there.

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

## Confirming it's you {#confirm}

Some actions have a lasting impact, so the console asks you to **confirm it's you** first: with a code from your authenticator app if you use two-factor sign-in, or else with your password. It is never a choice between the two. Each confirmation is good for **15 minutes**, in that browser or that CLI. Signing in to the console counts as one, through a sign-in link too; approving a CLI login does not, nor does a console opened by an agent app through Meshploy Cloud. These ask:

- making someone an admin, adding one or inviting one;
- creating an admin agent, giving it a key or letting an application act as it, as preparing a [migration](/concepts/migration) does;
- deleting the workspace;
- turning the mesh policy on or off;
- removing a storage integration, where backups go, restoring the system backup, no longer making it or pausing it, or keeping its backups for fewer days;
- in **production** only: wiping a database, writing to it from the Explorer, restoring a backup over it, no longer backing it up or pausing its backups, keeping its backups for fewer days, removing a workload that no service owns with its data, deleting a database, a volume or a project, and destroying a stack that holds a database, or with its volumes. In a level below, these go through without asking, and so does deleting the level itself.

If you use two-factor sign-in and lost your phone, sign out and in again with a recovery code: that counts as confirming. An account that signs in by a link only, with no password, confirms by opening the console from its link again, and does these in the console, not in the CLI.

In the CLI, `meshploy auth confirm` asks in the terminal. An agent cannot confirm, nor can an AI assistant acting as you, so both are refused these.

## Agents {#agents}

An **agent**, such as an AI assistant or a CI job, is a member that signs in with a token instead of a password, and is granted access the same way. See [Agents & MCP](/concepts/agents).

## Terms {#terms}

- **Admin** {#admin -> roles}: Manages the workspace and every project in it.
- **Member** {#member -> roles}: Sees and changes only what they were granted.
- **Machine owner** {#owner -> mesh}: The person a machine on the mesh acts as, who decides what it reaches.
- **Enforced** {#enforced -> mesh}: The mesh lets each machine reach only what its owner may use, internal routes included.
- **Grant** {#grant -> grants}: Access to a project or a resource at a level: view, deploy, create, update or delete.
- **Confirm it's you** {#reauth -> confirm}: Your authenticator code, or your password without two-factor, asked again before an action with a lasting impact. Good for 15 minutes.
