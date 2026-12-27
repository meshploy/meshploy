---
id: runners
title: CI runners
summary: GitHub Actions jobs run on your own machines, each on a fresh runner that is removed when the job ends.
pages: [runners]
---

## Runners on your machines {#runners}

A **runner** is what runs a GitHub Actions job. A workflow can ask for one of this workspace's pools instead of GitHub's hosted runners, and its job runs on machines you already pay for.

An owner or admin turns runners on under Features, and then Runners is in the sidebar.

Every runner is new. It takes exactly one job, then it is removed with everything the job wrote, so nothing one job leaves behind reaches the next.

## The runners App {#app}

Meshploy registers runners through a GitHub App of its own, made in two clicks on GitHub. The App may manage your organisation's self-hosted runners and nothing else. It cannot read your code, and it receives no events: Meshploy asks GitHub for work, so this works even when your workspace has no public address.

## Pools {#pools}

A **pool** keeps runners for one GitHub organisation, or one repository of it. Its name is what a workflow asks for:

```yaml
jobs:
  test:
    runs-on: ci
```

When GitHub has jobs for the pool, Meshploy starts that many runners, up to the pool's **maximum**, and each takes one job. CI is build work, so by default runners go to **every machine that builds**: builds-only machines and those that build and run apps. Choose machines instead, any in the cluster, to keep a pool to them. **Sandboxed** gives each runner its own kernel, safer for code you do not fully trust.

A pool's name must be free in the GitHub organisation. GitHub knows runners by name, so two pools sharing one would take each other's jobs, even from two different Meshploy installs. Meshploy refuses a name the organisation already has.

**Pause** stops a pool starting runners; GitHub keeps its jobs waiting until you resume it. Runners already running finish their jobs.

## Runner size {#size}

Each runner reserves its **size** on its machine, so jobs never fight for CPU: **Small** 1 CPU and 2 GB, **Standard** 2 CPU and 4 GB, **Large** 4 CPU and 8 GB. A runner may use twice its CPU while the machine is idle; its memory is capped at its size.

The pool's page says how many runners each machine has room for at once, from what the machine has free after its apps. When that is fewer than the pool's maximum, jobs past it wait for room.

## When nothing runs {#waiting}

The pool's page says why its jobs wait:

- **At capacity**: every runner it may have is busy. Raise its maximum, or choose more machines.
- **No room**: the machines it may use have no room for another runner of its size. Choose a smaller size or more machines.
- **Runners cannot start**: a runner failed before taking a job, often because its image cannot be pulled. New ones wait two minutes, so a broken pool does not start runners forever.
- **Connecting to GitHub**: the pool is opening its link with GitHub, which takes a few seconds.

A runner GitHub gives no job within 15 minutes is removed, from GitHub too.

## Docker in jobs {#docker}

Runners have no Docker by default: no daemon to wait for, and nothing privileged on your machines. Tests, linting and deploys need none. Build images with Meshploy's builder instead, which keeps a warm cache.

## Job history {#history}

Each pool keeps the jobs it ran for 30 days: the repository, workflow and job, what triggered it, the machine, how long it waited and ran, and the result, with a link to the run on GitHub. New jobs appear on top as they finish, and **Load more** reads further back. Logs stay on GitHub, where you already read them.

## Terms {#terms}

- **Runner** {#runner -> runners}: what runs one GitHub Actions job; here, a fresh one per job on your machines.
- **Pool** {#pool -> pools}: runners for one GitHub organisation, asked for by name with runs-on.
- **runs-on** {#runs-on -> pools}: the line in a workflow that says where its job runs; a pool's name.
