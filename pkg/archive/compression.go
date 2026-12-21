package archive

import "archive/zip"

type CompressionMethod uint16

const (
	CompressionMethodStore   CompressionMethod = CompressionMethod(zip.Store)
	CompressionMethodDeflate CompressionMethod = CompressionMethod(zip.Deflate)
	// CompressionMethodRAR identifies entries compressed with a RAR algorithm.
	// Uses a value outside PKWARE ZIP compression method IDs.
	CompressionMethodRAR CompressionMethod = 0x5241
)
