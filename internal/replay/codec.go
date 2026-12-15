package replay

import (
	"compress/bzip2"
	"io"

	"github.com/klauspost/compress/zstd"
)

func newZstdReader(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
}

func newBzip2Reader(r io.Reader) io.Reader {
	return bzip2.NewReader(r)
}
