//go:build !readium_nocloud

package archive

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestS3ArchiveWithoutContentLengthDoesNotPanic(t *testing.T) {
	s3Client := s3.New(s3.Options{
		Region:      "us-east-1",
		Credentials: aws.AnonymousCredentials{},
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        make(http.Header),
					ContentLength: -1,
					Body:          io.NopCloser(bytes.NewReader(nil)),
					Request:       req,
				}, nil
			}),
		},
	})
	s3URL, err := url.AbsoluteURLFromString("s3://bucket/archive.zip")
	require.NoError(t, err)

	var openErr error
	require.NotPanics(t, func() {
		_, openErr = NewS3ArchiveFactory(s3Client, RemoteArchiveConfig{}).Open(t.Context(), s3URL, "")
	})
	assert.Error(t, openErr)
}
