package mcpinit

import (
	"errors"
	"fmt"
	"io"
	"os"
)

var errNotRegularFile = errors.New("not a regular file")

// maxHostConfigFileBytes bounds one host configuration file; anything past this is not one.
const maxHostConfigFileBytes = 1 << 20

func readHostConfigFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, hostConfigOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w (%s)", errNotRegularFile, info.Mode().Type())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHostConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxHostConfigFileBytes {
		return nil, fmt.Errorf("host config file %s exceeds the size ceiling of %d bytes", path, maxHostConfigFileBytes)
	}
	return data, nil
}
