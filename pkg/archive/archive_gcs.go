//go:build !readium_nocloud

package archive

import (
	"context"
	"io"

	"cloud.google.com/go/storage"
	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/util/url"
)

type GCSArchiveFactory struct {
	client     *storage.Client
	config     RemoteArchiveConfig
	options    *ZIPOptions
	rarOptions *RAROptions
}

// Open implements ArchiveFactory
func (e GCSArchiveFactory) Open(ctx context.Context, location url.URL, password string) (Archive, error) {
	absLocation, ok := location.(url.AbsoluteURL)
	if !ok {
		return nil, errors.New("GCS archive location is not an absolute URL")
	}
	handle, err := absLocation.ToGSObject(e.client)
	if err != nil {
		return nil, errors.Wrap(err, "invalid GCS archive location")
	}

	// Get object attributes
	attrs, err := handle.Attrs(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get GCS archive's attributes")
	}

	// Setup remote archive reading (ZIP or RAR)
	return openRemoteArchive(ctx, RemoteArchiveReaderFromGCS(handle, attrs), e.config, password, e.options, e.rarOptions)
}

// CanOpen implements SchemeSpecificArchiveFactory
func (e GCSArchiveFactory) CanOpen(scheme url.Scheme) bool {
	return scheme == url.SchemeGS
}

// OpenBytes implements ArchiveFactory
func (e GCSArchiveFactory) OpenBytes(ctx context.Context, data []byte, password string) (Archive, error) {
	return nil, errors.New("GCS archives must be opened with Open")
}

// OpenReader implements ArchiveFactory
func (e GCSArchiveFactory) OpenReader(ctx context.Context, reader ReaderAtCloser, size int64, password string, minimizeReads bool) (Archive, error) {
	return nil, errors.New("GCS archives must be opened with Open")
}

func NewGCSArchiveFactory(client *storage.Client, config RemoteArchiveConfig) GCSArchiveFactory {
	return GCSArchiveFactory{
		client: client,
		config: config,
	}
}

// NewGCSArchiveFactoryWithOptions returns a factory of remote GCS archives
// opened with the given ZIP options.
func NewGCSArchiveFactoryWithOptions(client *storage.Client, config RemoteArchiveConfig, options ZIPOptions) GCSArchiveFactory {
	return GCSArchiveFactory{
		client:  client,
		config:  config,
		options: &options,
	}
}

// NewGCSArchiveFactoryWithArchiveOptions returns a factory of remote GCS
// archives opened with format-specific ZIP and RAR options.
func NewGCSArchiveFactoryWithArchiveOptions(client *storage.Client, config RemoteArchiveConfig, options ArchiveOptions) GCSArchiveFactory {
	z := options.ZIP
	r := options.RAR
	return GCSArchiveFactory{
		client:     client,
		config:     config,
		options:    &z,
		rarOptions: &r,
	}
}

// GCS-specific reader
type remoteGCSReader struct {
	handle *storage.ObjectHandle
	attrs  *storage.ObjectAttrs
}

func (r remoteGCSReader) ReadRange(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	rdr, err := r.handle.NewRangeReader(ctx, offset, length)
	if err != nil {
		return nil, err
	}

	// User is responsible for closing the reader
	return rdr, nil
}

func (r remoteGCSReader) Size() int64 {
	return r.attrs.Size
}

func RemoteArchiveReaderFromGCS(handle *storage.ObjectHandle, attrs *storage.ObjectAttrs) RemoteArchiveReader {
	return &remoteGCSReader{
		handle: handle,
		attrs:  attrs,
	}
}
