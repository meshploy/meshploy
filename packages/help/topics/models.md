---
id: models
title: Models
summary: Model files your apps read, downloaded once to the machine they run on and checked.
pages: [models]
---

## Models {#models}

A **model** is a set of files an app needs but does not contain, such as an ONNX file for recognising faces. You add it to a project once and **attach** it to the apps that read it. Each app finds the files in a folder, `/models/<name>` unless you choose another. The folder is read-only.

Attach it from the model's page, or from the app's Configuration page. The app has the files from its next deploy.

This keeps large files out of your images. A new deploy of your code does not download the model again.

Meshploy brings the files. Your app loads them and does the work with them. A chat model can also be [run as an API](#run), which needs no code.

## Where the files come from {#sources}

- **Hugging Face**: name a repository and choose the files you need. You rarely need all of them. Meshploy keeps the exact commit you saw, so a later change in the repository does not reach your apps until you take it.
- **Web addresses**: any file at an `https://` address.

Some repositories on Hugging Face are private, or ask you to accept their terms first. For those, save a **token** of an account that has access, then choose it when you add the model. All levels of the project can use it, and an admin can save one for every project. Meshploy checks the token when you save it, stores it encrypted, never shows it again, and sends it to Hugging Face only. Make a **fine-grained** token there that can only read, and only the repositories you need.

Every file is checked with its SHA-256 checksum. Hugging Face lists one for large files, and you can give one yourself. For a file without either, the first download sets it, and every later download has to match.

A file at a web address can need a signature in the address itself. Meshploy stores addresses encrypted, and shows the whole address only to people who may change the model.

Some kinds of file can **run code** when an app loads them: Python's pickle files, such as `.pt`, `.ckpt` and `pytorch_model.bin`. A matching checksum says the file is the one that was published, not that it is safe. Meshploy marks these files. Choose a `.safetensors`, `.onnx` or `.gguf` file when there is one, or use only publishers you trust.

A model has a license, set by whoever made it. Meshploy shows what the repository says and does not review it. Read it before you use a model for your business.

## Run a chat model as an API {#run}

A model with a `.gguf` file has **Run as an API** on its page. Meshploy makes an app of llama.cpp's server with the model attached, sets its memory and ready check, and deploys it. It answers the way OpenAI's API does, so most libraries work with it.

Only apps in your cluster can reach it, and they need its key. Meshploy puts the address, the key and the model's name in a variable group, as `OPENAI_BASE_URL`, `OPENAI_API_KEY` and `OPENAI_MODEL`. Attach the group to the apps that call it.

Before you run it, the page says how much memory it takes and whether a machine has that much. Once it runs, send it a message from the same page to see how it answers and how fast.

If the key may have leaked, use **Change key**. The app stops and starts again with a new key, then the apps of the same level that call it are started again too. Those in another level have to be deployed again, and the page names them.

The server runs without root rights and with a read-only disk, from one exact release, because it reads files made by other people. Deleting the app deletes its variable group too.

It is an app like any other. An update stops the running copy before it starts the new one, so a machine needs memory for one only, and the model does not answer for that moment. Change its memory, or settings such as `LLAMA_ARG_CTX_SIZE`, on its own page. To reach it from outside, make its port public and add a route. Callers still need the key. The app's [request limit](/concepts/services#request-limit) counts what comes through a route, not calls from apps in the cluster. It runs on the processor, so a small model answers at a reading pace and a large one is slow.

## Downloads {#downloads}

The first deploy that needs a model downloads it to the machine the app will run on, and says in its log how far it is. The version of your app that is running goes on until the files are there. If a download fails, the deploy fails with the reason, and what runs is left alone.

To save that wait, use **Download now** on the model's page before you deploy.

Attaching, detaching or changing a model takes effect at the app's next deploy.

An app that loads a model needs enough memory for it. The service's page says so when the model files are larger than its memory limit, and offers to raise it. A model also takes time to load, so give the app a [ready check](/concepts/services#ready-check): requests wait until it has finished. If it can only work on a few requests together, set a [request limit](/concepts/services#request-limit).

## Which machine {#placement}

The files are kept on the machine's own disk, so an app with a model runs on a machine that has it. Meshploy uses the machine the service is pinned to, or the one its volumes are on. Otherwise it prefers a machine that already has the files, then the one with the most memory free.

A copy that nothing has used for a week is removed, and one of files you have since changed goes sooner. It is downloaded again when an app needs it.

## In a stack file {#stacks}

A stack can name the models of a service, under its `x-meshploy`:

```yaml
x-meshploy:
  models:
    - name: auraface
      huggingface: fal/AuraFace-v1
      revision: af6d057c9b0ec4071d4c49c80e3539258798b609
      files:
        - path: glintr100.onnx
      mount: /models/auraface
```

The revision has to be a commit, so that applying the file again gives the same files. `token` names a saved token. For web addresses, leave `huggingface` and `revision` out and give each file its `url`, and a `sha256` if you have one. A `name` with nothing else uses a model the project already has.

## Environments {#environments}

An app can use the models of its own level and of the levels above it, never of a level below. Promoting a service moves its image, not its models: each level keeps the ones it has, and the promote dialog says where they differ. A service that is new to a level brings its models with it.

## Terms {#terms}

- **Commit** {#revision -> sources}: The exact state of a repository. Leave it empty for the newest one now. Meshploy keeps that commit until you change it.
- **Token** {#token -> sources}: Proves to Hugging Face that your account may read a private or gated repository.
- **Key** {#key -> run}: What an app sends to be answered by a model that runs as an API. Without it, the model refuses.
- **SHA-256** {#checksum -> sources}: A file's fingerprint. With one, a download that differs in a single byte is refused.
