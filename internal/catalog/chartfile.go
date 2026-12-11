package catalog

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// valuesFromArchive returns <chart>/values.yaml from a chart archive; a chart without one has empty defaults.
func valuesFromArchive(archive []byte) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", fmt.Errorf("chart archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 8*maxChart))
	for range 10000 {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("chart archive: %w", err)
		}
		parts := strings.Split(strings.TrimPrefix(h.Name, "./"), "/")
		if h.Typeflag != tar.TypeReg || len(parts) != 2 || parts[1] != "values.yaml" {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxValues+1))
		if err != nil {
			return "", fmt.Errorf("chart archive: %w", err)
		}
		if len(b) > maxValues {
			return "", errors.New("chart archive: values.yaml is larger than 2 MiB")
		}
		return string(b), nil
	}
	return "", errors.New("chart archive: too many files")
}
