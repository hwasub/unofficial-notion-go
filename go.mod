module github.com/hwasub/unofficial-notion-go

go 1.27.0

toolchain go1.27.5

// These releases declare the module path gitlab.com/hwasub/unofficial-notion-go
// and cannot be built under this path. Use v0.2.7 or later.
retract [v0.2.2, v0.2.6]
