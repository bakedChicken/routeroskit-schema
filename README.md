# routeros-schema

I want to resurrect a Terraform provider for RouterOS (see [RouterOSKit-Provider](https://github.com/bakedChicken/routeroskit-provider)), but there's no proper schema available for the devices. You can use `/console/inspect` to get a lot of useful type information, but it only shows what’s available on the RouterOS instance you’re running, with its particular hardware and installed packages. I wanted to cover the builds I couldn’t run locally, too.

So I decided to extract the type definitions straight from the firmware `.npk` packages. The extractor reads them without running RouterOS and writes a JSON schema for each version and architecture.

I believe this is the most complete RouterOS schema and that I can build a Terraform provider from it.

## Schema definitions

The schemas are in [the repo](./schemas), and I intend (wish me luck) to update them with every RouterOS version, including betas.

So far I’ve extracted 2,472 JSON schemas for 309 RouterOS versions, starting with 7.1beta1. That’s one schema per version for each of the eight architectures: `arm`, `arm64`, `i386`, `mips`, `mmips`, `powerpc`, `smips`, and `tile`. Add-ons with console definitions are merged into the schema for the same version and architecture. If I missed something, I’d appreciate a contribution.

## Extract a schema yourself

```sh
go run main.go fetch --withAddons 7.1 x86
go run main.go extract ./*-7.1.npk
```

The first command downloads the main NPK and its add-ons. The second reads those NPKs and writes `7.1-i386.json` in the current directory. Leave off `--withAddons` to download just the main package.

Here’s what RouterOS 7.1 on x86 expects for the `address` argument to `/ip/address add`:

```sh
jq -c '.menus["/ip/address"].commands.add.address' 7.1-i386.json
```

```json
{"type":"tuple","of":[{"type":"ipv4"},{"type":"int","min":0,"max":32}]}
```

An IPv4 address and a prefix length. Drop the last `.address` from the query to see every argument to `add`.

## Where the definitions are

An NPK contains package metadata and a SquashFS image. The console definitions are regular files in the filesystem:

```text
.npk
└── SquashFS
    ├── nova/lib/console/<address>.mem
    └── bndl/<package>/nova/lib/console/<address>.mem
```

The second path is for an add-on bundled in the same NPK. A separate add-on comes in its own NPK.

The `.mem` files hold the records that describe the CLI. A command record points to its arguments, and an argument record points to its name. Finding the string `address` in the file isn’t enough: the links tell you where it belongs.

The filename is the base address in decimal. `1073741824.mem` starts at `0x40000000`, so a pointer to `0x40000120` takes you to byte `0x120` in that file. A pointer can also lead to another `.mem` file. Following those links is how the extractor rebuilds the menu and command tree.

Boolean and integer records can have the same byte layout. Their class IDs distinguish them, but an ID doesn’t tell you which type it represents, and it can change between builds.

We know `/certificate add trusted` takes a boolean. So the decoder finds that argument, reads its class ID, and calls the other arguments with that ID `bool` in the same build. That known argument is the anchor. An anchor can also point inside a type: `/ip/pool add ranges` is a list, and its `/elem` anchor identifies the element type as `ipv4-range`.

The [anchor table](./internal/decode/anchors.json) is part of the [decoder](./internal/decode/decode.go).

Some values contain several typed pieces. For example, the CAPsMAN access-list `time` argument in 7.1 combines a start time, an end time, and days of the week. In JSON, a `pattern` lists those pieces in order under `of`, with names and separators where the decoder can read them.

## Download the bundle

The release workflow attaches `routeros-schemas.json.zst` to [tagged releases](https://github.com/bakedChicken/routeros-schema/releases). It’s one Zstandard-compressed JSON object: look up `["7.1"]["i386"]` to get the same schema as `schemas/7.1-i386.json`.

Build it locally with Nix:

```sh
nix build .#schema-archive --out-link routeros-schemas.json.zst
```

To regenerate the checked-in schemas:

```sh
nix run .#regenerate -- /path/to/firmware
```

The directory needs a base NPK for each checked-in schema. The command accepts either `<version>-<arch>.npk` or MikroTik’s original filenames. Put the matching add-on NPKs in the same directory to include their definitions.
