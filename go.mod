module github.com/adewale/olsen

go 1.26.0

require (
	github.com/corona10/goimagehash v1.1.0
	github.com/dsoprea/go-exif/v3 v3.0.1
	github.com/inokone/golibraw v1.0.2
	github.com/mattn/go-sqlite3 v1.14.55
	github.com/mccutchen/palettor v1.0.0
	github.com/schankst/resize v1.1.0
	github.com/seppedelanghe/go-libraw v0.5.0
	golang.org/x/image v0.49.0
)

require (
	github.com/dsoprea/go-logging v0.0.0-20200710184922-b02d349568dd // indirect
	github.com/dsoprea/go-utility/v2 v2.0.0-20221003172846-a3e1774ef349 // indirect
	github.com/go-errors/errors v1.5.3 // indirect
	github.com/golang/geo v0.0.0-20261230143411-6f3754ae3639 // indirect
	github.com/lmittmann/ppm v1.0.2 // indirect
	go.yaml.in/yaml/v2 v2.4.5 // indirect
	golang.org/x/net v0.65.0 // indirect
	gopkg.in/yaml.v2 v2.4.0 // indirect
)

// go-exif v3 imports the old YAML path. A direct replacement would load
// go.yaml.in/yaml/v2 under two module paths when tidying dependency tests.
replace gopkg.in/yaml.v2 => ./internal/compat/yamlv2
