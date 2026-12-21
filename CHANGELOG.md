# Changelog

All notable changes to this project will be documented in this file.

**Warning:** Features marked as *alpha* may change or be removed in a future release without notice. Use with caution.

## [Unreleased]

### Added

- Read-only RAR archive support in `pkg/archive` (RAR 1.5–4.x and RAR 5.0 / WinRAR 7.x; stored and compressed; non-solid and solid; password-protected files and encrypted headers) using pure-Go `github.com/nwaples/rardecode/v2`. `DefaultArchiveFactory` (`Open`, `OpenBytes`, `OpenReader`) and remote archive factories (`HTTPArchiveFactory`, `S3ArchiveFactory`, `GCSArchiveFactory`) auto-detect RAR alongside ZIP by magic bytes without adding extra requests for remote ZIPs. Includes a RAR4/RAR5 block-header scanner for O(1) seekable ranged reads and local `sendfile` streaming of stored unencrypted entries, `CRC32Checksum()`, and raw compressed access for non-solid compressed entries
- New RAR and combined archive configuration APIs in `pkg/archive`: `RAROptions`, `RARArchiveConfig`, `ArchiveOptions`, `DefaultRARMaxDictionarySize` (128 MiB default dictionary limit), `CompressionMethodRAR`, `NewRARArchive`, `NewRARArchiveWithConfig`, `NewArchiveFactoryWithArchiveOptions`, `NewHTTPArchiveFactoryWithArchiveOptions`, `NewS3ArchiveFactoryWithArchiveOptions`, `NewGCSArchiveFactoryWithArchiveOptions`, and `IsRAR`
- Password-protected ZIP decryption in `pkg/archive` supporting Traditional PKWARE (`ZipCrypto`, including data-descriptor check bytes) and WinZip AES (`AE-1` and `AE-2` with AES-128, AES-192, and AES-256 via PBKDF2-HMAC-SHA1, little-endian AES-CTR, and HMAC-SHA1-80 authentication) across local, in-memory, `ReaderAt`, and remote HTTP/S3/GCS archives, plus `GoZIPArchiveConfig.Password` and `archive.ErrBadPassword`. Encrypted entries without a password and unsupported schemes (PKWARE Strong Encryption, WinZip AE-3) continue to return `zip.ErrAlgorithm`
- `MediaType.IsRAR()` and `MediaType.IsArchive()` helpers in `pkg/mediatype`
- `ComicInfo.xml` (Anansi v2.0/v2.1) metadata and page-list parsing in `pkg/parser/image` (`ParseComicInfo`, `ComicInfo`, `ComicPageInfo`, `ComicPageType`, `ComicInfoManga`, `ComicInfoMetadataPrefix`, `SchemaTypeComicIssue`). `ImageParser` automatically parses `ComicInfo.xml` from CBZ/CBR/image archives (bounded to `manifest.MaxManifestSize` and tolerant of non-UTF-8 encodings and UTF-8 BOMs), setting `@type` to `https://schema.org/ComicIssue` and mapping title, summary, GTIN identifier, release date, BCP 47–normalized language, deduplicated genres and contributors (including cover artists with MARC role `cov`), publisher/imprint, series/alternate series with numeric and Unicode-fraction positions, RTL reading progression (`Manga=YesAndRightToLeft`), Schema.org metadata extensions (`schema:issueNumber`, `schema:contentRating`, `schema:sameAs`, `schema:keywords`), remaining fields under `OtherMetadata`, and `<Pages>` metadata (`FrontCover` → `rel="cover"`, `Story` → `rel="start"`, `DoublePage` → `page="center"`, image dimensions/size, and `Bookmark` → `TableOfContents`)

### Changed

- `mediatype.SniffArchive` now classifies `.cbr`, `application/vnd.comicbook-rar`, `application/x-cbr`, and content-sniffed RAR comic archives as `mediatype.CBR` rather than `mediatype.CBZ`; `MediaType.IsPublication()` now includes `CBR`, and `MediaType.IsPrecompressed()` includes RAR formats via `IsArchive()`
- `FileAsset`, `HTTPAsset`, `S3Asset`, and `GCSAsset` now recognize RAR and CBR archives alongside ZIP archives when sniffing and creating archive fetchers

## [0.18.0]

### Added

- The rich audiobook parser reads explicit author, narrator, publisher, subtitle, description and sort-title fields from iTunes MP4 tags. It records the iTunes album ID as an alternate publication identifier and associates an artist or composer ID with the matching author. This may be fine-tuned in the next version based on the discussions in [this PR](https://github.com/readium/architecture/pull/199)
- `archive.ZIPOptions`, `GoZIPArchiveConfig`, `NewGoZIPArchiveWithConfig`, `NewArchiveFactoryWithOptions`, `NewHTTPArchiveFactoryWithOptions`, `NewS3ArchiveFactoryWithOptions` and `NewGCSArchiveFactoryWithOptions` configure per-archive ZIP decompressors, legacy filename decoders (`DecodeName` and `DecodeNames`), and archive size bounds without mutating process-wide `archive/zip` state. `DefaultArchiveFactory.CanOpen` complements `CanOpenScheme`
- `archive.EntriesWalker` lets callers walk archive or exploded-directory entries incrementally with context cancellation and early termination (`fs.SkipAll`). This function avoids breaking the existing `Entries` one for backwards-compat
- `mediatype.PSD` (`image/vnd.adobe.photoshop`) is recognized as a bitmap format (while excluded from `IsPrecompressed()`), and `SniffBitmap` falls back to magic-byte signatures for PNG, JPEG, GIF, WebP, TIFF, BMP, AVIF, JPEG XL and PSD when hints or extensions do not identify another format
- `mediatype.OfHints`, `OfArchive`, `OfBytesPrefix`, `OfFileWithArchiveFactory` and `OfBytesWithArchiveFactory` expose light hint-only sniffing, sniffing of an already-opened archive, safe prefix sniffing without treating embedded ZIPs as the outer container, and custom archive factories during sniffing
- `fetcher.FileFetcherOptions`, `DefaultMaxListedEntries` and `NewFileFetcherWithOptions` bound directory listings and propagate custom archive factories during folder sniffing; `fetcher.ReadResourceAsStringUpTo`, `converter.MaxDocumentSize` and `iterator.MaxDocumentSize` bound whole-document reads into memory
- `uritemplates.EachValue` iterates URI template variable names without allocating a slice
- `webpub.Option`, `NewParserWithOptions`, `WithLocalParentDirectories`, `WithRemoteResources`, `ErrRemoteResourceRefused` and `streamer.Config.WebPubOptions` control parent-directory traversal for local bare manifests and remote HTTP(S) resource access
- Exported error sentinels `parser.ErrNoParser`, `image.ErrNoBitmap` and `audio.ErrNoAudioFile`, plus `parser.GuessPublicationTitleFromLinks`

### Changed

- The rich audiobook parser reads up to 32 MiB per track for metadata, including chapter titles. It limits tables of contents to 16,384 entries and 16 MiB of track and chapter text, skipping playlists and per-track chapter lists that exceed the entry limit, and caps the cache kept by `audio.WithRetainedCache()` at 64 MiB per publication. Tracks remain playable when optional metadata exceeds these limits
- The audiobook cover service identifies embedded JPEG, PNG, GIF, WebP, BMP and still-image AVIF covers from their contents. It uses the detected format and dimensions for the cover link and skips unsupported formats and invalid image headers
- Bare Readium Web Publication manifests on the local file system now restrict relative resource lookups to the manifest's own directory by default; pass `webpub.WithLocalParentDirectories` (or `streamer.Config.WebPubOptions`) to allow `../` HREFs to climb into parent directories
- Image and audiobook reading orders are now sorted in natural path order folder by folder (so `2.png` precedes `10.png` and `Track 2.mp3` precedes `Track 10.mp3`) using decoded paths rather than escaped HREFs
- Plain and rich `AudioParser` decline CBZ/CBR assets and non-ZAB containers holding no audio tracks, allowing `audio.NewParser()` to be placed in `streamer.Config.Parsers` ahead of the default rich parser without claiming comics or arbitrary archives; `playlistTOC` also bounds total playlist bytes read across candidates to 4 MiB
- `pdf.PositionsService` caps generated positions at `pdf.MaxPageCount` (100,000) and the PDF byte length, returns a single position list in `PositionsByReadingOrder` for the single PDF reading-order item, and is selected in `WebPubParser` only when the reading order is a single PDF resource; `pdf.ParseMetadata` no longer decodes unused XMP streams
- `fetcher.CodeBadRequest` is now `400` (`http.StatusBadRequest`) instead of `502`, and `mediatype.New` rejects media types with more than `mediatype.MaxParameters` (32) parameters; removed the unused `github.com/deckarep/golang-set` dependency

### Fixed

- The audiobook parser checks tag lengths, MP4 box boundaries and chapter sample offsets before reading them. It also handles cached reads and streams past the end of a track and omits non-finite durations and bitrates from the manifest
- Audiobook playlists resolve track paths relative to the playlist and use a bare filename as a fallback only when it identifies one track. Sparse PLS indexes and deeply nested XSPF playlists have bounded parsing costs
- Cancelling an audiobook parse now stops metadata reads and prevents further tracks from being scheduled
- The audiobook and image parsers handle archive entries with a missing media type without panicking
- ZIP archives refuse encrypted entries with `zip.ErrAlgorithm`, restrict `MinimizeReads` raw deflate handling to `zip.Deflate`, decode CP437 and non-UTF-8 entry names, normalize climbing, duplicate and directory-colliding entry paths while keeping raw-name lookup aliases, verify whole-read CRCs and uncompressed lengths, clamp 64-bit declared sizes safely, grow large ranged and `zran` reads incrementally, use 32 KiB buffers when streaming local or compressed entries, and return `-1` with `io.ErrUnexpectedEOF` on short ranged skips
- Remote ZIP archives (`HTTPArchiveFactory`, `S3ArchiveFactory`, `GCSArchiveFactory`) prefetch the central directory in a single range request, validate ZIP64 entry counts against actual headers, propagate the caller's `ctx` while opening, default non-positive `RemoteArchiveConfig.Timeout` values to 60s, and reject S3 objects missing `ContentLength` instead of panicking
- `HTTPAsset` falls back from `HEAD` to `GET` on HTTP 403/405/501, opens bare remote manifests without requiring `Accept-Ranges` or `Content-Length`, content-sniffs generic remote responses (reusing preloaded manifest bytes on first read), and refines generic remote ZIPs via `mediatype.OfArchive`; `HTTPFetcher` handles decoded filenames containing `%`, `:`, spaces or Unicode without panicking and matches equivalent path spellings
- `FileAsset.CreateFetcher` returns the archive error when a local file meant as a ZIP cannot be opened instead of falling back to a single-file `FileFetcher`, and re-sniffs with the caller's `ArchiveFactory`; `FileFetcher` types known extensions without opening files, respects `ctx` cancellation during directory walks, compacts collected `FileResource` weak pointers, and checks file size before seeking past EOF on Windows
- `mediatype` sniffing shares memoized content across sniffers in a pass, honors `Charset` hints, scans XML root elements and HTML doctypes without decoding entire files into DOM trees, avoids opening trailing data in `OfBytesPrefix` as an archive, skips nested hidden/`__MACOSX`/`Thumbs.db` segments at any depth (including `\` separators), ignores stray non-publication files and gallery `index.html` files when classifying comic or audio archives, and compares media type parameters without set allocations
- `Manifest` parsing sizes link and metadata slices from valid candidates, parses `links` once, rejects missing `metadata` and non-object elements in `readingOrder`/`spine`/`resources`, treats JSON `null` as a no-op across `UnmarshalJSON` implementations, validates non-negative integer fields (`Width`, `Height`, `Size`, `NumberOfPages`, `Position`, `OriginalLength`), parses ISO 8601 dates and RFC 3339 lowercase or leap-second timestamps without defaulting invalid dates to year 1, reads JSON-decoded `Properties.Contains()` slices, and guards `LinkList` media-type helpers against nil media types
- `HREF`, `url` and `uritemplates` reject empty `{}` expressions instead of panicking, treat empty templated HREFs as empty relative URLs, bound URI template expansions and fall back safely when parameters do not form a valid URL, normalize IDN hosts with ports and uppercase letters safely within DNS length bounds, and decode/uppercase path percent-escapes in place without per-escape allocations
- LCP encryption validation (`Properties.Encryption()`, `MergeEncryption`, `Decryptor`, `DecryptPublication`, `DecryptRWP`, `DecryptEPUB`, `EncryptPublication`, `EncryptRWP`, `EncryptEPUB`) treats `encrypted` objects missing an `algorithm` or schemeless `AES-256-CBC` declarations as encrypted rather than in the clear, failing closed on decryption and refusing double encryption
- `Streamer.Open` closes built services, replacement fetchers and archives on every error or panic path (`ArchiveFetcher.Close` is now idempotent); `Publication.PositionsFromManifest` decodes positions from JSON and bounds the read; `MediaOverlayFactory` expands each item's HREF once rather than per SMIL alternate; and publication services (`Positions`, `Content`, `GuidedNavigation`, audio `coverService`) handle zero HREFs without panicking and skip URL normalization on unrelated resource reads
- XML parsing (most important in EPUB metadata files such as OPF) is now tolerant of non-UTF-8 character set declarations, which prevented some EPUBs from being parsed (found by the bookshop.org team)

## [0.17.1] - 2026-11-26

### Added

- `converter.WithDecorativeImages` keeps the images that the guided navigation HTML converter leaves out because they have nothing to say when a document is read aloud. Images with `role="presentation"` or `role="none"` are emitted with the `presentation` role alone, and images with an empty `alt` and no other accessible name as any other image, without a description. It's meant for inspecting the images of a document: without it, the output is the same as before

### Changed

- The `visual` access mode is only inferred from the manifest (`streamer.Config.InferA11yMetadata`) when the reading order contains an image or a video. Previously, one listed anywhere in the resources was enough, which made nearly every EPUB with a cover `visual`: the manifest doesn't tell whether such an image is used, nor if it's a cover or decorative. Finding that out takes inspecting the documents referencing it, which is left to the caller
- The guided navigation HTML converter references the image an `<svg>` embeds through an `<image>` element (`href` or `xlink:href`) with `imgref`, like it does for `<img>`. As a result, such an SVG is now part of the output even when it has no accessible name. When there are several images, the first one is referenced

## [0.17.0] - 2026-11-25

This is a significant release, centered around two things: adding LCP support, and hardening the toolkit

### Added

- New `protection/lcp` package implementing Readium LCP, derived from readium-lcp-server and rewritten to stream resources. It is interoperable with `lcpencrypt` and LCP reading systems, and handles publications and licenses as untrusted input (see the package documentation)
    - `ContentProtection` opens LCP-protected publications in the streamer, given a user passphrase or user key. It requires a `Verify` function to validate licenses, unless `InsecureSkipVerify` is set. Reading a deflated resource whole into memory is limited to 256 MiB by default (`MaxInflatedLength`), streaming it isn't
    - `EncryptEPUB`/`DecryptEPUB` and `EncryptRWP`/`DecryptRWP` protect or unprotect an EPUB or Readium Web Publication package, copying everything else byte for byte. Anything they can't handle safely, such as inconsistent declarations or encrypted remote resources, is an error
    - `EncryptPublication`/`DecryptPublication`, and `DecryptBuilder` for `streamer.Config.OnCreatePublication`, do the same for a parsed publication, to be written by a packager
    - `InjectLicense` embeds a license into a protected EPUB or Readium Web Publication package
    - `License` models an LCP License Document of the basic profile or a production one (1.0, and 2.0 to 2.9), read with `ParseLicense` or `ReadLicense`. It is unlocked with a user key or, for the basic profile, a passphrase
    - `Verifier` validates licenses as reading systems do: signature, provider certificate, revocation (e.g. with `RevokedBy`) and rights
    - `Decryptor` is a resource transformer with efficient random access to resources that weren't compressed before encryption. `EncryptContent`/`DecryptContent` and lower-level streaming primitives are available too
- `streamer.Config.ContentProtections` unlocks protected publications with the credentials given to `Streamer.Open`, through the new `protection.ContentProtection` interface
- `protection.MarshalEPUBEncryption` serializes an EPUB `META-INF/encryption.xml`. The `protection` package also exports constants for the LCP license paths and content key retrieval method, and identifies font obfuscation with `IsFontObfuscation`, `AlgorithmIDPFObfuscation` and `AlgorithmAdobeObfuscation`
- `fetcher.ReadResourceUpTo`, `ReadResourceAsXMLUpTo` and `ReadResourceAsJSONUpTo` read a resource into memory up to a given size, failing with `fetcher.ErrResourceTooLarge` beyond that
- `protection.MaxMetadataSize`, `manifest.MaxManifestSize`, `epub.MaxDocumentSize` and `mediatype.MaxDocumentSize` (32 MiB each) limit the metadata files, manifests and documents read into memory
- New optional interfaces for resources, implemented by the toolkit's own where applicable: `fetcher.FileBacked` and `FilePinner` (identify the local file a resource is read from, and only read from that file), `Located` and `LocationPinner` (the same for the URL of a remote resource, see `fetcher.PinLocation`), and `Stable` (the source can't change while it is read). The entries of archives have the counterparts `archive.FileEntry`, `PinnableEntry` and `StableEntry`
- `fetcher.Exhaustive` is implemented by fetchers whose `Links` list every resource they serve: archives, directories, and S3 and GCS prefixes
- `fetcher.ResourceError` implements `Unwrap`, so that `errors.Is` and `errors.As` inspect its cause
- `epub.GetPackageDocumentPaths` returns the package documents of every rendition of an EPUB, and `epub.ResourceID` the identifier of a resource in the EPUB parser's encryption data
- `url.URLFromPath` creates a relative URL whose decoded path is exactly the given one, such as a file name holding `%`, `?` or `#`
- `manifest.ParseLinkHREF` parses the href of a link as `LinkFromJSON` does
- `manifest.Strings` can be unmarshalled from either a single string or an array of strings, mirroring how it is marshalled
- `MediaType.IsFont()` and `MediaType.IsPrecompressed()` report whether a media type is a font's, and whether it is conventionally stored compressed (bitmap images, audio, video, ZIP-based formats)
- `pub.ServiceHrefPrefix` is the prefix of the HREFs served by publication services (`~readium/`)

### Changed

- The EPUB parser merges the declarations of a resource listed several times in `encryption.xml` (`protection.MergeEncryption`), rather than taking the last one, which could drop the original length an earlier one declares: declarations which can't hold together are an error. `epub.ParseEncryptionEntries` returns all of them. Resources are identified by their decoded path in the container, as archives resolve them, so that hrefs spelled differently, such as `chapter.xhtml` and `%63hapter.xhtml`, are the same resource: `epub.PublicationFactory.EncryptionData` is keyed by decoded path
- `manifest.ManifestFromJSON` returns an error for a nil object, such as the JSON document `null`, rather than a nil manifest without error
- The EPUB parser now assigns the DRM scheme of `encryption.xml` entries individually, like the Kotlin and Swift toolkits: in an LCP-protected EPUB, only the entries whose key is retrieved from the license get the LCP scheme, and obfuscated fonts never carry a DRM scheme. Previously, every entry got the scheme detected for the whole container
- The EPUB parser no longer declares the compression of resources stored without it (`Method="0"`) as `none`, so it is left out of manifests, and keeps compression methods EPUB doesn't define (such as `93`) instead of taking them for no compression. It also honors the compression method when the original length is missing or invalid, instead of ignoring both

### Fixed

- LCP publication reads retain the checked source link and bind HTTP requests to its URL through resource transformations. These reads reject redirects and keep a private copy of the checked URL. HTTP resources and remote ZIPs validate byte ranges before consuming the response.

- LCP, S3 and GCS resources normalize negative range starts. File and archive streams handle ranges ending at the largest 64-bit offset.
- Ranges with a negative end no longer make ZIP entries, exploded-archive files, `FileResource`s, `BytesResource`s and `TransformingResource`s panic, and negative starts no longer misalign font deobfuscation: a negative start is the start of the resource, and an end before the start is "range not satisfiable". `BytesResource.Stream` clamps ranges ending beyond the resource, which panicked too
- `TransformingResource.Stream` no longer returns an error (with no cause) when it succeeds
- `ArchiveFetcher` and `FileFetcher` list file names as paths rather than encoded hrefs: `page%20one.txt` was listed as `page one.txt`, serving that file instead, `a#b.txt` as `a`, and a name such as `100%.png` made the whole listing fail. Names which were listed correctly keep their href. `ArchiveFetcher` resolves the dot segments of hrefs, so that `./c:file.txt`, the spelling of `c:file.txt` as a relative URL, is found
- `FileFetcher.Get` no longer races with concurrent calls, and with `Close`
- `S3Fetcher.Links` lists every object of the prefix rather than its first 1000, without empty links for folder placeholders, and `GCSFetcher.Links` lists the objects of subfolders too. Both list empty files, the objects of the root of a bucket, fail on object names which can't be paths of the package (such as `images//cover.jpg`) and beyond 100,000 objects rather than list some, list object names as paths rather than encoded hrefs, and no longer race or share their cached listing with callers
- `FileFetcher`, `ArchiveFetcher`, `S3Fetcher` and `GCSFetcher` no longer serve the local resource at the path of a URL with a scheme or an authority, e.g. `https://example.com/secret.txt`
- `ArchiveFetcher.Links` reports the failure of the walk of an exploded archive, e.g. an unreadable directory, rather than list the files found until then (`archive.EntriesLister`)
- `epub.GetRootFilePath` reports why an invalid rootfile path can't be parsed, rather than "no error"
- The EPUB parser no longer overflows the stack, which terminates the process, on media overlays referring back to their item, and bounds the alternates of a link, in nesting, and of the publication, in total: fallbacks and media overlays follow the same chain, a cycle stops it, and links sharing references no longer multiply them without bound
- Exploded archives opened at `.` no longer misname their entries, or panic on one-character names
- `S3Asset` and `GCSAsset` can be the root of a bucket, with or without a trailing slash (`s3://bucket` was the object `.`)
- The Web Publication parser no longer panics on a manifest which is JSON `null`, and neither does `Manifest.UnmarshalJSON`, which leaves the manifest unchanged for `null`, as `encoding/json` does
- The entries of a local ZIP archive are no longer streamed from another file than the one opened, e.g. once the archive was replaced, and entries shorter than they declare, e.g. in a truncated archive, are an error rather than reported complete. Whole entries are read to their end, so that an entry longer than it declares, or with a bad checksum, is an error too
- Range reads of ZIP entries, exploded-archive files and `FileResource`s no longer allocate the requested range before clamping it to the resource: a range ending far beyond a small resource could exhaust the memory, or panic
- The detection of EPUB protections (`protection.IdentifyEPUBProtection`) and the EPUB parser no longer read DRM metadata files such as `encryption.xml` whole whatever their size: a package of a few hundred kilobytes made them allocate gigabytes. They fail beyond `protection.MaxMetadataSize`
- The parsers and the media type sniffer no longer read the documents of a package whole whatever their size, which a small package could inflate a thousandfold: the Web Publication parser's manifest, the EPUB parser's container, package, navigation, display options and media overlay documents, the audio parser's playlists, and the archive entries and JSON content the sniffer decodes. Declared documents larger than their limit are an error, including the EPUB navigation document and display options, whose read errors are otherwise ignored, while oversized playlists, which the audio parser looks for among the files of the package, are skipped, and the sniffer doesn't recognize oversized content
- LCP decryption refuses resources declaring a compression other than `deflate` (or `none`), which it used to serve still compressed, as if they were not
- ZIP archives no longer allocate memory from the entry sizes they declare without checking them first: a few hundred bytes of crafted EPUB could require gigabytes of memory to be parsed. Declared sizes must fit in the archive (stored entries as large as their content, deflated entries within deflate's maximum ratio), whole entries are only allocated at once up to 64 MiB, and remote archives stream large entries instead of reading them whole first
- `FileFetcher` and exploded archives no longer serve files outside of their directory through symbolic links: a symbolic link is only followed when it leads to a file of the same directory. They also skip named pipes and devices, which could block reads, and `FileResource.File()` is empty for files they don't serve
- `TransformingResource.File()` and the EPUB font `DeobfuscatingResource.File()` no longer return the path of the untransformed file, which consumers serving the file directly would have sent instead of the transformed bytes

## [0.16.2] - 2026-11-15

### Added

- New `readium_nocloud` build tag that leaves out S3 and Google Cloud Storage support: the `S3*` and `GCS*` types and functions in the `archive`, `asset` and `fetcher` packages, and `AbsoluteURL.ToS3Object`/`ToGSObject`. The AWS and Google Cloud SDKs and gRPC are left out with them, so programs that only read local files or HTTP get a much smaller binary (e.g. `go build -tags readium_nocloud`). Thanks to @ardeshirj for the contribution
- `Properties.Layout()` is back as a helper on link properties. It returns the resource's `layout` hint as a `manifest.Layout`. The helper was removed in 0.11.0, when it returned an `EPUBLayout`

### Changed

- Accessibility metadata now serializes to JSON in its compact form when it holds a single value: a single `conformsTo` profile is written as a string instead of a one-item array, and an `accessModeSufficient` holding one access mode is written as a string instead of a nested array. To support this, `A11y.AccessModesSufficient` now has the named type `manifest.A11yPrimaryAccessModeLists`, which has the same underlying `[][]A11yPrimaryAccessMode` type
- Updated dependencies, including `pdfcpu` 0.16 (the PDF parser was adapted to its new context-aware API), the AWS SDK, the Google Cloud Storage client, `golang.org/x/*` etc.

## [0.16.1] - 2026-09-26

### Changed

- Tasked AI with drilling down and finding ways to increase the performance of the code, in particular the EPUB parsing
    - Various XML parsing (OPF, container.xml, navdoc, SMIL) have been optimized, such as by skipping XML queries and crawling the DOM tree directly. Allocations have been reduced, and speed increased
    - HTML parsing for guided navigation documents was improved, decreasing allocations
    - The OPF is parsed in a "streaming" manner, which takes advantage of the layout almost always being the same in EPUBs - metadata -> manifest -> spine. Across ~73 various EPUBs, the OPF optimizations together reduced decoding time by ~20%, allocate ~29% fewer bytes, and decrease total opening time by ~10%
    - Some of the image analyzer code was optimized, in particular the code related to visual hashes
    - Benchmarks were added to the tests for future performance optimization
- Ran `go fix` on the codebase, which applied various modernizations to the code, such as replacing `interface{}` with `any`
- Updated dependencies

## [0.16.0] - 2026-09-14

### Changed

- **Breaking:** The guided navigation service of EPUBs and WebPubs (*alpha*) has been split into two services:
    - The media overlay service (`epub.MediaOverlayFactory`, registered as `pub.MediaOverlayService_Name`) only converts SMIL media overlays. It still replaces each SMIL alternate in the manifest, now with an expansion of the new `~readium/media-overlay.json{?ref}` link (`pub.MediaOverlayLink`). The swapped alternates are the only way it surfaces in the manifest, it is never advertised in the manifest's `links`, and it serves them regardless of the service being public. It no longer falls back to converting (X)HTML content, and when the publication has no SMIL alternates, the service doesn't exist
    - The new `pub.HTMLGuidedNavigationServiceFactory` (registered as `pub.GuidedNavigationService_Name`, advertised as `~readium/guided-navigation.json{?ref}` in the manifest's `links` when public) only converts (X)HTML documents, including ones that also have a SMIL overlay. No alternates are added to `readingOrder`/`resources` items. It accepts converter options, e.g. `converter.WithTextRefLocators()`
    - Both services cover documents in `resources` as well as the reading order now (previously reading order only); next/prev links only chain reading order items, each service pointing at its own endpoint
    - `epub.MediaOverlayFactory` takes no configuration anymore, and both parsers register both services
- Change the recognized `rendition:layout` for this format from `scrolled` to `roll` instead as per the [EPUB spec](https://www.w3.org/TR/epub-34/#sec-roll)
- Add a special check for EPUBs that comply with the nonstandard Japanese webtoon spec that is reasonably widespread (in Japan), and marks them as scrolled as well

### Added

- The HTML -> guided navigation converter (*alpha*) can now locate every object in its source document: with the new `converter.WithTextRefLocators()` option, each object carrying roles gets a `textref` pointing at its source element — the element's fragment id when it has one (`chapter.xhtml#par1`), or a `css()` fragment with a unique CSS selector otherwise (`chapter.xhtml#css(body%20%3E%20p:nth-child(3))`, anchored to the closest ancestor with an id). Objects that carry nothing but a role (e.g. a separator) are emitted when the option is on, since the locator alone makes them useful. New `TextCSSSelector()` accessors on `GuidedNavigationObject` and `GuidedNavigationDescription` parse the selector back out of a reference; `TextFragmentID()` no longer reports a `css()` fragment as if it were an id

### Fixed

- The media overlay service factory no longer panics when a manifest link has an alternate without a media type
- The CSS selector generator shared by the content service and the guided navigation textref locators no longer panics when its escaping produces a selector cascadia cannot parse back. It now pins the element's position with an nth-child instead

## [0.15.1] - 2026-07-08

### Added

- New `audio.WithRetainedCache()` option for the rich audiobook parser: the read-cache blocks fetched while probing stay attached to the parsed publication, and serving its audio files answers those byte ranges — plus the resources' lengths — straight from memory. Chapter-title samples are also pulled through the block cache (costing up to one block of extra transfer per chapter while parsing) so they are retained too. The retained ranges (container headers and chapter samples) are exactly what a browser's demuxer requests before starting playback of an M4B, so with the option enabled those startup requests are served without touching the remote source: in a replay of Chrome's real request sequence against an archive.org M4B with 18 chapters, time to playback dropped from ~6.5s to ~1.6s (and the per-chapter probes from ~0.4s to ~4ms), for roughly one block of memory per chapter and a slightly more expensive parse. Recommended for servers that open once and serve many times; skip it for one-shot parsing

### Changed

- The HTTP, S3 and GCS fetchers now share resource metadata (content length) across the resources they create, so serving many requests for the same bare file performs a single HEAD (or HeadObject/Attrs) call over the fetcher's lifetime instead of one per request. The size is typically already known from parsing the publication, which removes an origin round trip from the time-to-first-byte of every range request a browser makes while streaming media — this matters especially for M4B audiobooks with chapters, where browsers reads every chapter-title sample (one ranged request each) before starting playback

## [0.15.0] - 2026-07-08

### Added

- Parsing of bare Readium Web Publication Manifests (e.g. a standalone `manifest.json`, `.audiobook` or `.divina` manifest file) is now implemented. Previously, trying to open one would panic with `remote HttpFetcher not implemented!`. The publication's resources are served relative to the manifest's location, whether it lives on a local file system or on a remote source (HTTP(S), S3, GCS):
    - HREFs climbing above the manifest's directory (e.g. `../audio/track.mp3`) are supported: the publication is rooted at the topmost directory reached by the manifest's HREFs, and all HREFs are normalized relative to that root
    - Absolute HTTP(S) HREFs in a manifest are fetched as-is using the parser's HTTP client, since a manifest is free to reference resources hosted anywhere
    - For implementers: this is enabled by the new `asset.RelativePublicationAsset` interface (`Location` + `CreateRelativeFetcher`), which the file, HTTP, S3 and GCS assets all implement
- Publications parsed from a WebPub manifest or package now get services attached: a positions service for publications conforming to the PDF (single-PDF reading order only), Divina, or EPUB profiles, and a content (text extraction) service when the reading order contains HTML resources. Previously, WebPubs got no services at all
- "Heavy" (content-based) sniffing of Readium Web Publications is now implemented in the `mediatype` package, closing a long-standing TODO. Bare manifests and packages containing a `manifest.json` are now recognized by their content, including the profile-specific (audiobook, Divina) and LCP-protected variants
- OPDS 2 feeds and publications are now also detected by heavy sniffing, matching the behavior of the other toolkits
- New `TransformHREFs` functions on `Manifest`, `Metadata`, `Link`, `LinkList`, `Contributors` and `PublicationCollectionMap` to apply a transformation to every HREF in a manifest (used for the HREF normalization mentioned above)
- New `fetcher.NewHTTPResource` function to create a `Resource` serving the contents of an HTTP(S) URL
- New `fetcher.EfficientStreamer` interface: a `Resource` can report whether its `Stream` retrieves only the requested byte range from the underlying source, making it at least as efficient as `Read` even for remote sources. The HTTP, S3 and GCS resources report true (their `Stream` is a single ranged request piped through as it arrives), and archive entry resources report true for stored entries but false for deflate-compressed ones (whose ranged `Stream` decompresses from the entry start, unlike `Read` which uses a persistent random-access index). Consumers serving remote publications over HTTP can use this to stream media instead of buffering entire ranges in memory
- Guided navigation documents can now be generated from XHTML/HTML content (*alpha*): the new `guidednavigation/converter` package converts an HTML resource into a guided navigation document
- The EPUB guided navigation service now covers the entire reading order: resources with a SMIL media overlay are served from it as before, while XHTML/HTML resources without one fall back to the new HTML conversion. Next/prev links traverse all guidable resources in reading order
- WebPubs with (X)HTML contents now get a guided navigation service too

### Changed

- EPUB parsing has been optimized:
    - ZIP archive entries are now looked up through a lazily-built index instead of scanning the archive's entire file list for every resource access
    - `encryption.xml` is now read and parsed only once: `protection.IdentifyEPUBProtection` returns the document it already parsed as a new second return value, and the EPUB parser reuses it
    - DRM detection now probes directly for the well-known protection files instead of listing every resource in the publication first
    - Whitespace collapsing of navigation titles no longer uses a regexp
- Streaming publication resources to network connections (e.g. HTTP responses) can now use the kernel's zero-copy `sendfile` fast path: `Stream` calls on local file resources (whole and ranged), stored (uncompressed) entries of local ZIP archives, and the raw deflate passthrough (`StreamCompressed`/`StreamCompressedGzip`) all copy straight from a bare file handle instead of bouncing through userspace buffers. Streams also use a private file handle per call, so concurrent streams of the same resource no longer serialize
- Streaming stored ZIP entries no longer pays a CRC32 verification pass on every serve; checksums are still verified by `Read`-based access
- Streaming stored entries of remote (or otherwise reader-backed) ZIP archives now copies with a 2 MiB buffer instead of `io.Copy`'s 32 KiB, so a large media stream costs one range request per 2 MiB rather than one per 32 KiB. The buffer is deliberately larger than the default remote range-cache threshold so streamed media blocks don't churn the range cache
- `CompressedAs(CompressionMethodStore)` now correctly reports true for stored ZIP entries and exploded-archive entries; it previously returned false for anything but the deflate method
- MP4 (M4B) chapter-title samples, which are often scattered throughout the file, are now fetched in parallel. This can significantly reduce the time it takes to open remote audiobooks with many chapters. The audio parser's `WithConcurrency` option now also bounds this within-file read parallelism
- Parsing a publication whose mediatype promises a profile is now validated like the existing LCPDF check: an Audiobook or Divina publication (or manifest) that doesn't conform to its profile is rejected
- The order of content sniffers has changed: OPDS, LCP license, and WebPub sniffing now run before archive sniffing, so that a package containing a RWPM `manifest.json` isn't misdetected as a CBZ or ZAB
- `mediatype.NewSnifferFileContent` now returns a pointer, and the sniffer context has a new `Close` function which the sniffer uses to release resources once sniffing is done. Previously, archives opened during sniffing were leaked until garbage collection
- `url.FromFilepath` now makes relative paths absolute against the working directory, and handles Windows drive paths (`C:\dir` becomes `file:///C:/dir`). `AbsoluteURL.ToFilepath` performs the reverse conversion, fixing the opening of publications via file URLs on Windows
- Updated dependencies

### Fixed

- Ranged `Read` calls on S3 resources ignored the computed byte range and downloaded the entire object
- Path traversal in fetchers: a `..` in a link HREF handed to the HTTP, S3, or GCS fetcher could address resources outside the fetcher's root (base URL, key or object name prefix). Resources are now contained within the root, the way the file fetcher sandboxes its directory. The file fetcher also no longer matches sibling paths sharing a prefix (e.g. `dir-other` passing as inside `dir`)
- The S3 and GCS fetchers now decode percent-encoded HREFs before looking up objects, so links to object keys containing e.g. spaces resolve correctly
- Concurrent ranged reads of the same local file resource could interfere with each other because they shared the file handle's offset; ranged reads are now position-independent and full reads are serialized
- `Relativize` on URLs only gave up when both the scheme and the host differed, so URLs could get relativized across different schemes or hosts
- Errors while probing for EPUB DRM files (e.g. a timeout on a remote source) are now surfaced instead of being treated as "no DRM"
- Archive entries treated a negative range start as widening the requested range; it is now clamped to 0, consistent with the file fetcher
- Opening an entry of a remote ZIP archive could download the rest of the archive from the origin: the local-file-header probe issued an open-ended range request and then drained it to EOF before closing. Since an entry is re-opened for every ranged read, seeking through a large media file inside a remote archive re-downloaded the archive tail on every request. The probe now drains at most 4 KiB before aborting the transfer, and the headers of entries too large to precache are now cached, so subsequent opens of the same entry make no remote request at all
- Ranged `Read` calls on stored ZIP entries read and discarded every byte before the range start — downloading the whole prefix, for remote archives — instead of seeking. They now seek directly to the range via the raw entry reader (also skipping the CRC32 pass, consistent with `Stream`)
- `Stream` on an HTTP resource required a `206 Partial Content` response even when streaming the whole resource, where no `Range` header is sent and origins correctly answer with `200 OK`, so whole-resource streams always failed. HTTP response bodies are now also closed on error paths in the HTTP resource's `Read` and `Stream`

### Removed

- `SnifferContext.ContentAsRWPM`, a placeholder that panicked when called, has been removed. Heavy sniffing of RWPM content is now actually implemented (see above)
- The content (text extraction) service is no longer attached to EPUB and WebPub publications; the guided navigation service replaces it. It's still available in the code if you need it

## [0.14.0] - 2026-06-06

### Added

- The audiobook parser has been dramatically improved (coded largely by Claude Opus 4.8, xhigh setting). Audiobook refers to any non-WebPub audiobook, such as a folder of audio files, a ZIP with audio files, or a single audio file (.m4b, .mp3, .opus etc.). The previous implementation was techincally non-compliant, as `bitrate` and `duration` were not included in the generated manifest. The new implementation does the folowing:
    - Parses ISO-BMFF (MP4) containers (.m4a, .m4b, .mp4 etc.), OGG containers (.ogg, .opus) etc.
    - Extracts basic metadata, such as title, author, subject, and adds it to the metadata of the WebPub manifest, along with duration and bitrate
    - Exposes the audiobook's cover as a link in the WebPub manifest
    - Builds a WebPub TOC based on individual file names or TOCs inside audio files. .m3u, .m3u8, .pls, .xspf, .cue are also supported as indpendent metadata files
    - Tries to reduce the amount of range requests that have to be made through caching, and tries to reduce latency the initial metadata parsing causes when opening files remotely by making requests in parallel
- Detection of other popular DRM schemes besides LCP. This includes: Adobe ADEPT, Apple Fairplay, Kobo, B&N, and any other generic encryption scheme using `encryption.xml`. There's still not any particular action taken for these DRM schemes, but it lays the groundwork for future decryption or error throwing when a particular DRM scheme is detected

### Changed

- The zran code now uses the [Readium-hosted fork](https://github.com/readium/zran) instead of the personal fork created by @chocolatkey
- When calling `ConformsTo` on a manifest (and publication), the contents of the manifest's `metadata.conformsTo` is now checked for conformance *before* scanning of the reading order and other checks are performed. Whether this is the best approach is TBD
- Various parsers (audio, image, pdf) were moved to their own folders
- The `mediatype` package has gotten some changes based on the other toolkits:
    - `MP3` is now `MPEGAudio`
    - FLAC, MP4, MPEGVideo were added as new mimetypes
    - Some more audio extensions were added to the sniffer

### Fixed

- The HTTP fetcher would, when making byte range requests, only accept an HTTP 206 response. But if the full range is requested (start = 0 and end = 0), HTTP 200 is also an acceptable response
- A slash was being added as a prefix to WebPub manifest links for exploded ebook folders

## [0.13.4] - 2026-03-09

### Changed

- The mimetype for OPUS is now the modern `audio/opus`, to align with the other toolkits
- The mimetype string matcher now removes spaces, so that `audio/ogg; codecs=opus` and `audio/ogg;codecs=opus` are the same when searching for a match

### Fixed

- Fixed race condition causing local file reads to fail due to early closure

## [0.13.3] - 2026-02-27

### Fixed

- The `ConformsTo` function on manifests (and by extension, publications) mistakenly checked the manifest's `links`, not its `readingOrder`, for mediatypes that determine whether the manifest is conforming to a certain profile. This may have caused mistaken cases of a11y inferrence or Divina/Audiobook/EPUB/PDF profile detection.

## [0.13.2] - 2026-02-26

### Fixed

- Fixed a typo in the accessibility metadata (`describeMath` should be `describedMath`).
- File fetcher (for exploded local publications) would panic due to runtime cleanup bug
- Fetcher for archives and exploded publications were [not able to retrieve resources at paths containing special characters](https://github.com/readium/cli/issues/94), such as spaces

## [0.13.1] - 2025-12-08

### Changed

- Now that we not longer make full releases on GitHub for the go-toolkit, it's confusing to have `https://github.com/readium/go-toolkit/releases` as the JSON key for the toolkit version in manifests. The new value is `https://github.com/readium/go-toolkit#version`

## [0.13.0] - 2025-12-04

### Added

- Implemented [zran](https://github.com/madler/zlib/blob/master/examples/zran.h)-like reading of ZIP entries. This only applies to the start offset, not the total length of the resources. Particularly useful for e.g. streaming compressed videos where a browser will send `Range: bytes=0-` then abort when satisfied, which is already hopeless for us to handle. At least when users scrub through video/audio, we can take a `Range: bytes=XXXXXX-` header and start the remote range request for the resource closer to the start of the byte range. This happens in increments of 1MB
- Add CRC32 checksum function for `CompressedResource` to make direct copying of compressed resources to new archives easier

### Fixed

- Fixed bugged `Read` calls that aren't obligated to return the entirety of a resource. This was resulting in errors when reading partial ranges of resources, most notably ones that are range-read by browsers such as audio and video

### Changed

- Updated dependencies

## [0.12.1] - 2025-10-14

### Fixed

- If the `links` array in a manifest is empty, it was set to `null` when the manifest was serialized to JSON. Now, it is not included, which is the proper behavior

## [0.12.0] - 2025-10-14

All services are now hidden by default. This mainly affects implementers creating webservers, but you also shouldn't need to manually remove services just to produce clean manifest output. To restore previous functionality, set the `streamer.Config`'s `AddServiceLinks` to `true`

### Added

- ServicesBuilder now has a convenience function `Services` to get the names of all services currently in the builder
- ServicesBuilder now has a `ExposeLinks` and `HideLinks` function to toggle the exposure of a service via the links that get added to the WebPub manifest, as well as access to the service via its well-known link path. By default, services are **private**
- `streamer.Config` has a new property, `AddServiceLinks`. Setting this property is equivalent to calling the aforementioned `ExposeLinks` function for every service

### Changed

- `ServiceFactory` now has a required `public` property. This lets a service expose itself via the `Get` and `Links` function if set to true. This also means that by default, all services are now "private". That means they will not be added to manifests as links, or callable by said link's path. They are still directly accessible in Go code using e.g. `Publication.FindService`, and then directly calling their functions by casting them to the correct service type (see e.g. `Publication.Positions`)
- Upgraded dependencies

## [0.11.0] - 2025-07-30

The WebPub data the toolkit parses and provides has been updated to more closely match the latest WebPub spec. Pay close attention to these changes if you depend on the WebPub output in reading systems/libraries that use an older version of the spec!

### Added

- ServicesBuilder now has a convenience function `RemoveExcept` to remove unecessary services easily
- `metadata.altIdentifiers`, an array of alternative publication identifiers. Populated for EPUBs, current logic is rudamentary
- `contributor.altIdentifiers`, an array of alternative contributor identifiers. Populated for EPUBs, current logic is rudamentary
- `metadata.layout`, along with logic to figure out its effective value depending on the publication type. This replaces `metadata.presentation.layout`. It includes the new `scrolled` value for TTB content like webtoons

### Changed

- `metadata.readingProgression` can only be `ltr`, `rtl`, or empty. `auto`, `ttb`, `btt` are not recognized anymore

### Removed

- `metadata.presentation` no longer exists. Any properties that were parsed from EPUB will be available as keys in the metadata, using the full namespace + key URL, for example `http://www.idpf.org/vocab/rendition/#orientation`
- Link properties no longer contains helpers for `fit`, `clipped`, `orientation`, `overflow`, `spread`, `layout` values, as they are no longer recognized

### Fixed

- Potential bug in FileFetcher regarding OS file handle cleanup made safer

## [0.10.2] - 2025-07-11

### Added

- OnCreatePublication function added to Streamer config

### Changed

- Upgraded dependencies

## [0.10.1] - 2025-05-08

### Fixed

- Streamer was ignoring `InferIgnoredImages` parameter

## [0.10.0] - 2025-05-08

### Added

- New config option available when creating a `Streamer`: `InferIgnoredImages`, a list of hashes of images to ignore when when inferring nonvisual reading
- `analyzer.MatchImage` function that compares an image link's hashes with given hashes to check for a match
- `HashValue` has new `String` and `Equal` convenience functions. `HashList` has a new `Find` convenience function.

### Changed

- Renamed `analyzer.Image` to `analyzer.InspectImage`
- Slight adjustments to behavior of manifest properties functions

### Fixed

- Adds missing switch cases for WCAG 2.2 strings when inferring accessibility
- Pick up a11y metadata that's nested (due to `refines` property) in OPF `meta` elements

## [0.9.0] - 2025-04-30

### Removed

- The `cmd` folder has been removed, along with the `rwp` command and its command-line utilities including the web server. Please use [the new Readium CLI repo](https://github.com/readium/cli) as a replacement. The docker build and executable releases are also now migrated to that repository, and the `rwp` verbiage is now `readium`.

### Added

- Remote streaming of publications is now supported. Sources include HTTP servers (capable of byte range requests), Amazon S3 and S3-compatible object storage, Google Cloud Storage (GCS)
- Added a new helper to transform fetchers and resources into interfaces compatible with Go's `fs.FS` and `fs.File`
- Add support for `hash` property in links, with a list of recognized algorithms and utility functions
- A new `analyzer` package has been added that supports image analysis. We're not 100% sure this will remain in the toolkit, it could migrate to the cli repository.

### Changed

- In order to support remote streaming, a lot of APIs have been altered to accept a `context.Context` as the first parameter, to provide implementers with the ability to e.g. cancel a request to fetch a resource.
- `ReadAsString`, `ReadAsJSON`, and `ReadAsXML` functions have been removed from `Resource` and are instead available as helper functions.

## [0.8.1] - 2025-02-24

### Changed

- Docker containers & releases now properly build ARM (32-bit) images with v7 (not v6) support

## [0.8.0] - 2025-02-24

### Added

- Support for [EPUB Accessibility 1.1](https://www.w3.org/TR/epub-a11y-11/) conformance values
- `--version` flag for `rwp`
- Output of `go-toolkit` version in WebPub metadata. [Based on the Go module pseudo-version](https://github.com/readium/go-toolkit/issues/80#issuecomment-2673888192)

### Changed

- A11y `conformsTo` values are now sorted from highest to lowest conformance level

## [0.7.1] - 2025-02-07

### Added

- Add [TDMRep](https://www.w3.org/community/reports/tdmrep/CG-FINAL-tdmrep-20240510/#sec-epub3) support for EPUB 2 & 3.

### Fixed

- Fix typo in EAA exemption.

## [0.7.0] - 2025-01-31

### Added

- Implement support for [EPUB accessibility exemptions](https://www.w3.org/TR/epub-a11y-exemption/), with output in WebPub manifests

### Changed

- The a11y feature `printPageNumbers` has been renamed to `pageNavigation` as per #92
- Dependencies were updated to latest versions, code adjustments were made for changes in pdfcpu
