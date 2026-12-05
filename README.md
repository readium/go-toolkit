# Readium Go Toolkit

The Readium Go Toolkit aims to be a comprehensive SDK for e-books of various formats, covering parsing, streaming, extraction, protection, and eventually sampling & conversion. Supported formats include EPUB, WebPub (including DiViNa, Audiobook profiles), PDF (WIP), CBZ, various audiobook file formats, and even simple folders containing images or audio files.

The Go Toolkit powers the [`readium` CLI](https://github.com/readium/cli), a production-ready command-line application that uses almost all functionality offered by this codebase.

Documentation is a work-in-progress, feel free to contribute code snippets and usage guides!

## Planned features

- Sample generator
- EPUB & WebPub packager
- Web Content Protection (WCP)
- Simulated page count calculation
- Improved PDF metadata extraction and streaming
- Better comic metadata support, CBR support
- OPDS 2

## Build tags

- `readium_nocloud` leaves out the S3 and Google Cloud Storage support (`S3*` and `GCS*` in the `archive`, `asset` and
  `fetcher` packages, and `AbsoluteURL.ToS3Object`/`ToGSObject`), and with it the AWS and Google Cloud SDKs and gRPC.
  For programs that only read local files or HTTP, a much smaller binary: e.g. `go build -tags readium_nocloud`.
