# scion

What the scion protocol says of the objects: their ids, their encoding, the merges by lines. No network, no database.

`gitness-cli/scion` is a copy of this folder, as the two modules are separate: change both (`TestSameAsTheAPI` compares them).

`scionpb` comes from `scionpb/scion.proto`, which is the one of https://github.com/CarterT27/scion. To make it again, with `protoc`, `protoc-gen-go` and `protoc-gen-go-grpc`:

```shell
cd scionpb
protoc --go_out=. --go_opt=paths=source_relative,Mscion.proto=gitness-api/internal/scion/scionpb \
  --go-grpc_out=. --go-grpc_opt=paths=source_relative,Mscion.proto=gitness-api/internal/scion/scionpb scion.proto
```
