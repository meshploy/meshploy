---
id: agents
title: AI assistants, agents & MCP
summary: Connecting an AI assistant to Meshploy over MCP, as yourself or as an agent, and giving automation its own scoped keys.
pages: [connectors, agents]
---

## Connecting an assistant {#assistants}

Claude, Cursor, VS Code and other MCP clients connect to your gateway's MCP address, `https://console.<your-domain>/mcp`, shown on the **Connectors** page with each client's one step to add it, and **sign in**: the application sends you to the console to approve it, and it then works with **your** access, apart from server administration and [what only you can do](#confirm), such as deleting a production database. An owner or admin can instead let it act as one of the workspace's agents. As an admin agent, approving it asks you to [confirm it's you](/concepts/users#confirm) first. Each connection is listed on the **Connectors** page under Connected sessions, with your signed-in CLIs; admins also see it on your member page and on the **Access** page's Sessions tab. It can be disconnected from any of them, and one unused for 90 days stops working.

Claude on the web connects from the internet, so the console has to be reachable from it over HTTPS.

## Agents {#agents}

An **agent** is a member of your workspace that is not a person: an AI assistant, a CI job, a script. It is added like a member and granted access the same way, per project or per resource, so it can do exactly what it was given and nothing more. It signs in with a **token** instead of a password.

An agent hands out no lasting power: only a person invites a member, makes someone admin, creates an agent, gives one a key, or grants anyone access, and from the console or the CLI, not through an assistant connected over MCP. A key that leaks cannot leave behind someone with access that outlives it.

## What an agent can do {#access}

The agent's page shows it in three parts. **Access to projects** is a table where you tick each action on each project; nothing changes until you **Save**. **Sensitive actions** says which of them that access opens, what is missing when it does not, and what an app connected as the agent may not do. **The rest of the workspace** is set by its role.

Tick an action on a project's row for all its environments, or open the project with its arrow to tick it on one level (production or another), service, database, stack or job. A project with levels opens on its environments first, each with an arrow of its own. It works as a member's page does, and the same access can be given from the resource's **Access** tab: see [Granting access](/concepts/users#grants).

The **New key** dialog shows the same three parts for the role you pick, before the agent exists: a **member** starts with no project, an **admin** has them all.

## What an agent cannot do {#confirm}

Whatever its role and permissions, an agent is refused what asks a person to [confirm it's them](/concepts/users#confirm), such as wiping a production database, and what gives someone access. There is no setting to allow it. [Who can do what](/concepts/users#grid) has it all in one table.

Below production, with the right on the project, an agent erases data, cuts back backups and opens a service's terminal as a person does. An application you connected by signing in, such as an AI assistant, does less than a key even there: it opens no terminal, writes to no database, and adds no machine but a computer that joins the network only, as the desktop app does, because what it is asked may come from a text it read rather than from you.

## Tokens {#tokens}

An agent's key (its token) starts with `magt-` and is shown **once**, when it is made. Keep it like a password. It ends after **90 days** unless you choose otherwise when making it: 30 days, 1 year, a date of your own, or never. Keys can be rotated, which replaces the old one, or revoked. They are listed on the **Connectors** page, under Keys, for owners and admins. A key suits CI, scripts and MCP clients that take a pasted token; a client that signs in needs none.

## Deploying from CI {#ci}

A CI job uses the CLI with an agent's key; no AI is involved. Create a key for a **member** agent, grant the agent **view** and **deploy** on the project, which covers all its levels, production included, or on one level alone, production or staging, or on the service alone with **Give access** on its **Access** tab, and save the key as a secret of the repository. With GitHub Actions, in `.github/workflows/deploy.yml`:

```yaml
on:
  push:
    branches: [main]
jobs:
  deploy:
    runs-on: ubuntu-latest
    env:
      MESHPLOY_URL: https://api.example.com
      MESHPLOY_TOKEN: ${{ secrets.MESHPLOY_TOKEN }}
    steps:
      - run: sudo bash -c "$(curl -fsSL https://meshploy.com/install.sh)" _ --cli-only
      - run: meshploy service deploy api --project shop-staging --wait
```

The agent's page gives it with your address filled in: under **Connect**, choose **GitHub Actions (CI)**. The **Address** there is then the API's, not the MCP address. If the service already deploys on every push, turn its auto-deploy off, or each push deploys twice.

`--project` takes a project's slug, or a level's, which is the project's followed by the name the level was created with: `shop-staging` is the staging level of `shop`. `--wait` follows the deployment to its end, so the job fails when the deployment does.

## MCP {#mcp}

Meshploy speaks **MCP**, the protocol AI assistants use to call tools. An assistant with an agent's token can list and deploy services, read logs, check the environments board, and more, limited to what that agent was granted.

- **Remote**: the gateway serves MCP at `/mcp`. An assistant signs in to it, or uses an agent's key.
- **Local**: `meshploy mcp` runs the same tools on your machine, as the CLI's login, or as the agent whose key is in `MESHPLOY_TOKEN`.

Tools that belong to an operator, such as node tokens, system backups and querying databases directly, are left out of the remote server.

## Terms {#terms}

- **Agent** {#agent -> agents}: A workspace member that is not a person, granted access like one and signing in with a token.
- **Agent token** {#token -> tokens}: The agent's credential, starting magt-. Shown once; rotate or revoke it from the agent's page.
- **MCP** {#mcp -> mcp}: The protocol AI assistants use to call tools. Meshploy serves it at /mcp.
- **Connected assistant** {#connection -> assistants}: An MCP client someone signed in, acting as them or as an agent they chose, until it is disconnected.
