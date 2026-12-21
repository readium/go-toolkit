# LCP

Since version 0.17.0, the toolkit has integrated LCP encryption/decryption in the `github.com/readium/go-toolkit/pkg/protection/lcp` package. This package can be useful as a building block for systems converting e-books in Go, to easily encrypt an EPUB or WebPub (which includes audiobooks) with LCP. The full basic profile is also implemented  for license verification and user passphrase-based decryption. License signing and other license server components have not yet been implemented.

The original LCP specification & Go codebase had AES-GCM has an option for encryption, this has been completely removed, as AES-CBC is the correct way to go if you want to support partial, random reads within the file. The production profile also uses ECDSA instead of RSA (which the basic profile uses). Ed25519 keys are also supported, but are not currently used by the official spec.

## Encrypting a local EPUB with LCP

Here is a code snippet demonstrating the encryption of a local EPUB file, which is probably one of the most common usecases for the `lcp` package:

```go
package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/protection/lcp"
	"github.com/readium/go-toolkit/pkg/util/url"
)

func main() {
	contentKey, err := lcp.GenerateContentKey()
	if err != nil {
		// handle error
	}
	err = RepackageEPUB(context.Background(), contentKey, "input.epub", "encrypted.epub")
	if err != nil {
		// handle error
	}
}

// RepackageEPUB protects a local EPUB with a provided content key.
func RepackageEPUB(ctx context.Context, contentKey lcp.ContentKey, inputPath, outputPath string) error {
	u, err := url.FromFilepath(inputPath)
	if err != nil {
		return err
	}
	input := asset.FileWithMediaType(u, &mediatype.EPUB)
	return writeEncryptedFile(outputPath, func(dst *os.File) error {
		return lcp.EncryptEPUB(ctx, input, contentKey, dst, lcp.Options{})
	})
}

// Publish the output only after encryption and the final write have succeeded.
func writeEncryptedFile(path string, write func(*os.File) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lcp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = write(tmp)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
```
A similar function, `lcp.EncryptRWP`, exists for encryption of WebPubs.

Decisions about which files to compress and/or encrypt are handled automatically ,but can be customized with `lcp.Options`. If you are generating your own key (for example, using HMAC), it is imperative it be securely stored and securely generated. Do not directly use human-readable strings such as names or identifiers (such as an ISBN) as the content key, use the output of a secure hash function or a secure random source. If you don't know what I'm talking about, just use `lcp.GenerateContentKey()` as per the example, and store that value in a database.
