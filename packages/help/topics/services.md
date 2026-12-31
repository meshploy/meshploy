---
id: services
title: Services & builds
summary: What a service is, how Meshploy builds it from git or a folder or runs an image, and how a deploy, a rollback and a redeploy differ.
pages: [services]
---

## Services {#services}

A **service** is one long-running workload in a project: a web app, an API, a worker. It runs from a container image, either one you name (`nginx:1.27`, `ghcr.io/you/app:v3`) or one Meshploy builds: from your **git repository**, or from a **folder** on your computer.

A service has its own variables, ports, replicas and resource limits. Its page shows what it runs now and where that came from, its deployments, its pods and their logs, and a terminal into a running pod.

## Building from git {#building}

Meshploy clones the branch you choose and builds an image with one of two builders:

- **Railpack** looks at the code and works out how to build it, with no Dockerfile needed.
- **Dockerfile** builds your own Dockerfile, from the path you give.

A build runs as a job on a **build node**, pushes the image to your registry (the built-in one, or a registry you connected), then deploys it. The build log streams on the deployment's page, and the deployment records the branch and commit it built.

Each build node downloads Meshploy's builder image, about 180 MB, before its first build: the API checks every build node a minute after it starts (so after each upgrade) and every hour, and keeps the builder there between builds, so no cleanup removes it. A build waits for it only on a node that has not finished downloading it. While it downloads, the build log says about how much has arrived and how long is left, estimated from what the node is receiving. A build may run for an hour in all, download included, so on a node whose connection is too slow the log says the build will stop, and building on another node is the way through: turn off **Act as build node** on the slow one.

The service's page links the repository it builds from, which opens on its provider.

## Building from a folder {#folder}

A service can be built from a **folder** instead of a repository: an app that is not in git yet, or one an agent just wrote. Choose **Folder** as its source and drop the folder on the page, or run `meshploy deploy ./my-app` from a terminal. Either way the folder is packed where it is, sent, and built as a clone would be, with the same builders.

Some things are never sent: `.git`, installed dependencies such as `node_modules` (the build installs its own), and `.env` files, which hold secrets (an `.env.example` is kept). Neither is anything the folder's `.meshployignore` names, or what a `.gitignore` names in the folder it sits in, at any depth. Up to 100 MB can be sent once packed.

A new version replaces the last one: drop the folder again on the service's Configuration page, or run the command again. Rollback still goes back to earlier images. A deployment built from a folder says **Built from a folder**, and where a git build records its commit it records the first characters of the folder's fingerprint. Choosing a repository later builds from the repository instead.

## Commands {#commands}

Three optional commands. Left empty, each is worked out for you, as before:

- **Install command** (`pnpm install --frozen-lockfile`) and **build command** (`pnpm build`) replace the steps Railpack works out from the code. A Dockerfile build has its own steps, so they apply to Railpack only.
- **Start command** (`node dist/server.js`) replaces the command the image starts with, whether Railpack built it, a Dockerfile did, or it is an image you named. It runs through the image's shell, so `&&` and pipes work, and it changes on the next deploy with no rebuild. An image without a shell, such as a distroless one, cannot use it.

## Build cache {#build-cache}

A project keeps a **build cache**: layers from earlier builds, so the next build reuses what has not changed and is faster. It is shared by every service in the project, and after each build it is trimmed back under the server's limit (5 GB unless the server sets `BUILD_CACHE_LIMIT_GB`). A Railpack build drops the layers used least recently, so what the next build needs stays; a Dockerfile build over the limit starts its cache again. Nothing fails at the limit: a build is only slower when it cannot reuse a layer.

**Clear build cache**, in the project's settings or any of its services', empties it at once: to free the space, or to force a clean build.

## Deploying on push {#auto-deploy}

With **auto-deploy** on, a push to the tracked branch builds and deploys by itself. A GitHub connection reports every push through the Meshploy GitHub App; GitLab, Gitea and Bitbucket use a webhook on the repository, which Meshploy adds when its token allows. **Watch paths** narrow it to pushes that change certain folders, for a repository that holds more than one service.

The **deploy webhook URL** builds the service whenever it is called, from a CI job, a cron, or a public repository with no connection. The token in it is the only thing guarding it: treat it as a credential.

## Variables {#variables}

A service's own variables are set on its Configuration tab. It can also attach **variable groups**: shared ones, and the ones other services publish, such as a database's connection details. Its own variables win on a clash.

A value can refer to another with `${NAME}`, so `DATABASE_URL=${PRIMARY_DB_URL}` reads the database's published URL instead of a copy that goes stale. A reference to a name the service does not have is left as written and noted in the deploy's log. **Build variables** are a separate block, given to the builder only.

## Deploy, rollback and redeploy {#deploys}

- **Deploy** builds from git or the last folder sent, or deploys the configured image.
- **Rollback** runs an earlier deployment's image again, as it was, from the Deployments tab. Any deployment whose image is still kept can be rolled back to; one whose image was removed says **image removed**.
- **Redeploy** runs the current image again, for changed variables, and builds nothing.

A deploy fails at once when no online node can build, and after a few minutes when no node can take the service. It succeeds only once the new pods have stayed up for 10 seconds without restarting, so an app that starts and exits a moment later, on a missing variable say, fails the deploy with its own exit code rather than passing it.

A service made on its own keeps the images of its **last 3** deployments, set under Settings, Rollback: older ones are removed after each build, and when the limit is saved. An image another level runs is always kept, so a promotion never loses what it moved. Turned off, a service keeps every image it builds and the registry grows with each one. Services made before this was the default keep every image, and their level's Services page offers to move them to the last 3. A stack's services keep images as the stack says.

Removing an image frees its layers only once the built-in registry is garbage-collected, which the gateway does by itself at most weekly, when images were removed and no build is pushing.

## Ready check {#ready-check}

Some apps start at once but need time before they can answer, for example while they load a model. A **ready check** is a path in your app, such as `/ready`, that answers with a success only when it can take requests. Set it on the service's Configuration page.

With one, the new version gets no requests until the path answers, and the old version keeps serving until then. **May take up to** is how long loading may last before the deploy fails. If the app stops answering later, it gets no requests until it answers again. It is not restarted for that, unless you also give a path for it.

Without a ready check, an app counts as ready as soon as its process runs.

## Request limit {#request-limit}

Heavy work, such as running a model on a photo, can use up an app's memory when too many requests arrive together. A **request limit** on the service's Configuration page sets how many it works on **at once**, how many more **may wait**, and for how long. Whoever comes after that gets a `503` answer with a `Retry-After` header, which says when to try again.

The limit is for all replicas of the service together. It takes effect without a deploy. A connection that stays open, such as a WebSocket or a streamed answer, holds its place until it closes.

It counts only requests that come through a route. Another service that calls this one by its name inside the cluster is not held back, so let it use an internal route, or limit it in the app.

## What Meshploy keeps {#privacy}

Meshploy does not log or store the body of a request or of an answer. When an app cannot be reached, the server's log records the time, the address without its query string, and the error.

What your app **prints** is different. Its last output is kept, so that you can read the log of an app that has stopped. If your app prints what people send it, that is kept too, so leave personal data out of its log.

## Memory before a deploy {#memory}

The service's page warns you before a deploy when no machine has the memory the service asks for, or when it may use more than the machine has free now. The deploy's log says the same. It is a warning and stops nothing.

- **Memory request** is what a machine sets aside for the service. A machine without that much left cannot take it.
- **Memory limit** is the most it may use. Above it, it is stopped and restarted.

## When a service keeps stopping {#trouble}

A service whose container keeps dying can still say "running", because it is restarted each time. Meshploy reads why from its pods and says so on the service's page, on its card, in the services list and on the workspace overview:

- **Out of memory**: it went over its memory limit and was killed. Raise the limit on its Configuration page, under resources, or find what uses more than expected. The default of 512 MB is too little for many apps that load a model or a large dataset.
- **Keeps stopping**: its process exits and is restarted, with the exit code. Its log says why.
- **Cannot pull its image**, or **cannot start**: the image name, the registry's credentials, or its configuration needs fixing.
- **Needs a newer CPU**: the image needs a CPU feature the machine lacks (MySQL 8.4 needs x86-64-v2, MongoDB 5 and later needs AVX). Use a newer machine or an older image version. On a virtual machine, set the CPU type to host.

A restart stops counting once the service has stayed up for two minutes since, so a service that recovered, or restarted only while something it needs was starting, stops being flagged.


While it waits to restart, its **Logs** tab shows the run that exited, with its exit code, since the run about to start has written nothing yet. Stopping a service removes its pod and the pod's logs, so Stop keeps the last 500 lines it wrote, and the Logs tab shows them, with when it stopped, until it runs again.
## Filled in from the repository {#detect}

Choosing a repository and branch for a new service has Meshploy look at a few of its files first: the dependency files, the usual entry points and a Dockerfile. It says what it found under the repository, and fills in what fits:

- **Builder**: the repository's Dockerfile when it says how to start the app, Railpack otherwise.
- **Port**: from the Dockerfile's `EXPOSE`, or the framework's usual one.
- **Start command**: for a FastAPI, Flask, Django or Node.js app Railpack may not know how to start. Check it before deploying.
- **Memory limit**: more than the default when the app depends on something that needs it, such as PyTorch.

Only fields still holding their default are filled in, so nothing typed by hand is replaced. Every value stays editable, and the suggestions after the first build catch what a look at a few files cannot see.

## A repository with more than one app {#app-folder}

A repository can hold several apps, each in a folder of its own (a monorepo, often tied together by npm or pnpm workspaces, Turborepo or Nx), or one app kept in a folder beside other files. The look finds the folders with an app of their own and asks which one the service runs. Choosing one looks at that folder's app, builds from it, and deploys on a push only when the push changed it. A repository with a single app in a folder has that folder filled in. The folder can be changed later on the service's Config page, under Build.

**Create a service for each** makes one service per app at once, each looked at in its own folder and named after it, sharing the rest of the form.

An app of a JavaScript workspace that imports the workspace's own packages, such as `packages/ui`, cannot be built from its folder alone: the package manager links those packages in at the repository's root. Such an app is built from the root instead. The install runs for the whole workspace, and the build and start commands name the app in the package manager's own words (`pnpm --filter web... run build`, `npm run start --workspace apps/web`, Turborepo's `--filter`). A static site built with Vite or Create React App is served from its output folder through `RAILPACK_SPA_OUTPUT_DIR`, and an Nx app is built by name through `RAILPACK_NX_APP`. Pushes deploy it when they change its folder or a package it uses. The **Build from the repository's root** switch under the app's folder turns this on or off.

The look also names any folder recorded as another repository. That happens when an app was made inside the repository with its own `.git`, or added as a git submodule. Builds do not fetch those, so the folder is empty when the app is built. Remove the folder's `.git` and add its files, or deploy its own repository.

## Suggestions after a build {#hints}

Each build also looks at what the app is: its language, its framework and entry point, dependencies known to need a lot of memory, a Dockerfile in the repository. Set against the service's settings, that turns into suggestions on the service's page, each with its fix, and a line on the workspace overview:

- **No start command**: Railpack could not tell how to start the app, so its container has nothing to run. For a FastAPI, Flask, Django or Node.js app Meshploy suggests one, such as `uvicorn app.main:app --host 0.0.0.0 --port $PORT`, to check before saving. When the repository has a Dockerfile that starts it, building with that is offered too.
- **Likely to need more memory**: it depends on something like PyTorch, sentence-transformers or Puppeteer, which usually needs more than its memory limit.
- **Listens on a different port**: the start command, or the Dockerfile's `EXPOSE`, names a port other than the one the service sends traffic to.

A fix saves the setting; it reaches the running app on the next deploy, which the page offers. A suggestion goes away once the settings no longer match it, or when someone dismisses it, which sets it aside for everyone.

## Security updates {#security}

The template catalog lists serious security holes found in the apps it offers, with the version that closes each. When a running app's image is an older one, its page says so, and so does the workspace overview, whether it was installed from a template or by hand. An app that keeps its own files in a volume, as WordPress does, is only told of when it came from the template.

Meshploy does not update it for you, since a new version can change the app's data. Back it up, change the version in its image (in the stack's file for an app in a stack), and deploy. The notice goes away once the newer version runs, and cannot be dismissed before that. An image tag that names no exact version, such as `latest`, cannot be checked, so no notice does not mean an app is safe.

## Common tasks {#how-to}

- **Deploy from a repository.** New resource, choose Service, pick the git connection, repository and branch, then Deploy.
- **Deploy a folder from your computer.** New resource, choose Service, choose **Folder** and drop the folder in, or run `meshploy deploy ./my-app`.
- **Connect a database.** Attach the database's variable group on the service's Configuration tab, then use `${<NAME>_URL}` in a variable, and redeploy.
- **Go back to the last good version.** Deployments tab, choose an earlier successful deployment, Rollback.

## Terms {#terms}

- **Folder source** {#folder -> folder}: A service built from a folder sent from your computer, not a repository. Sent again, it replaces the last one.
- **Build node** {#build-node -> building}: A node that runs image builds. The gateway is one by default; any node can be made one.
- **Auto-deploy** {#auto-deploy -> auto-deploy}: Build and deploy on every push to the tracked branch.
- **Watch paths** {#watch-paths -> auto-deploy}: Only pushes that change these folders deploy; for a repository holding more than one service.
- **Deploy webhook** {#deploy-webhook -> auto-deploy}: A URL that builds this service whenever it is called. Its token is the only guard: treat it as a credential.
- **Install command** {#install-command -> commands}: Replaces the install step Railpack works out, such as pnpm install. Empty: Railpack decides.
- **Build command** {#build-command -> commands}: Replaces the build step Railpack works out, such as pnpm build. Empty: Railpack decides.
- **Start command** {#start-command -> commands}: Replaces the command the image starts with, run through its shell; changes on the next deploy without a rebuild. Empty: the image's own.
- **Out of memory** {#out-of-memory -> trouble}: The container went over its memory limit and was killed. Raise the limit under the service's resources.
- **Detected** {#detected -> detect}: What a look at the repository found, and the settings it filled in. Every one stays editable.
- **App folder** {#app-folder -> app-folder}: The folder of the repository the service's app is in, when it is not at the root. Builds start there, and pushes deploy only when they change it.
- **Build from the repository's root** {#workspace-build -> app-folder}: For an app that imports its JavaScript workspace's own packages: installed for the whole workspace, built and started by name.
- **Suggestion** {#hint -> hints}: Advice from the last build about how the service is set up, such as a missing start command or too little memory for what the app loads, with its fix.
- **Build cache** {#build-cache -> build-cache}: Layers kept from earlier builds, shared by the project's services and trimmed back to the server's limit after each build. Clearing it only makes the next build slower.
- **Redeploy** {#redeploy -> deploys}: Runs the image the service runs now again, for changed variables, without building.
- **Rollback** {#rollback -> deploys}: Runs an earlier deployment's image again, as it was.
- **Image retention** {#image-retention -> deploys}: How many built images a service keeps, 3 unless changed, which is how far back a rollback can go. Off keeps every image.
