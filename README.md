# routeros-schema

I wanted to know which commands RouterOS supports on hardware I don’t have. `/console/inspect` can tell me what’s on my router, but it can’t show me the commands from a WiFi package I haven’t installed.

Those command definitions ship in MikroTik’s `.npk` files. This project reads them without running RouterOS and writes a JSON schema for each version and architecture. The schema covers the packages you give it.

## Look up an argument

Start with the [schemas already in the repo](./schemas/). Here’s what RouterOS 7.1 on x86 expects for the `address` argument to `/ip/address add`:

```sh
jq -c '.menus["/ip/address"].commands.add.address' schemas/7.1-i386.json
```

```json
{"type":"tuple","of":[{"type":"ipv4"},{"type":"int","min":0,"max":32}]}
```

An IPv4 address and a prefix length. Drop the last `.address` from the query to see every argument to `add`.

## Extract a schema yourself

```sh
nix build
mkdir -p work
./result/bin/routeros-schema fetch -o work 7.1 x86
./result/bin/routeros-schema extract -o schemas work/routeros-7.1.npk
```

That writes `schemas/7.1-i386.json`. MikroTik calls the architecture `x86` in the download and `i386` in the package metadata. To include a separate add-on, give `extract` its `.npk` as well. Packages with the same version and architecture go into the same schema.

## Where the definitions are

An NPK contains package metadata and a [SquashFS](https://docs.kernel.org/filesystems/squashfs.html) image. SquashFS is a compressed, read-only filesystem. The console definitions are regular files in that filesystem:

```text
.npk
└── SquashFS
    ├── nova/lib/console/<address>.mem
    └── bndl/<package>/nova/lib/console/<address>.mem
```

The second path is for an add-on bundled in the same NPK. A separate add-on comes in its own NPK.

The `.mem` files hold the records that describe the CLI. A command record points to its arguments, and an argument record points to its name. Finding the string `address` in the file isn’t enough: the links tell you where it belongs.

The filename is the base address in decimal. `1073741824.mem` starts at `0x40000000`, so a pointer to `0x40000120` takes you to byte `0x120` in that file. A pointer can also lead to another `.mem` file. Following those links is how the extractor rebuilds the menu and command tree.

## Why the decoder needs anchors

A boolean and an integer can have the same record layout. Their class IDs distinguish them, but the ID doesn’t say “boolean” or “integer,” and it can change between builds.

We know `/certificate add trusted` takes a boolean. So the decoder finds that argument, reads its class ID, and calls the other arguments with that ID `bool` in the same build. That known argument is the anchor. An anchor can also point inside a type: `/ip/pool add ranges` is a list, and its `/elem` anchor identifies the element type as `ipv4-range`.

Some values contain several typed pieces. For example, the CAPsMAN access-list `time` argument in 7.1 combines a start time, an end time, and days of the week. In JSON, a `pattern` lists those pieces in order under `of`, with names and separators where the decoder can read them.

The [anchor table](./internal/decode/anchors.json) is part of the [decoder](./internal/decode/decode.go). Conflicting anchors stop extraction. An unresolved type is marked `unknown` so it can be investigated; the archive build won’t ship it.

## Download the bundle

[GitHub releases](https://github.com/bakedChicken/routeros-schema/releases) publish `routeros-schemas.json.zst`. It’s one Zstandard-compressed JSON object: look up `["7.1"]["i386"]` to get the same schema as `schemas/7.1-i386.json`.

Build it locally with:

```sh
nix build .#schema-archive --out-link routeros-schemas.json.zst
```
