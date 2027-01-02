// Package yaml provides the legacy import used by go-exif to read its tag table.
package yaml

import "go.yaml.in/yaml/v2"

// Unmarshal forwards the only operation go-exif needs to the maintained parser.
func Unmarshal(data []byte, out any) error {
	return yaml.Unmarshal(data, out)
}
