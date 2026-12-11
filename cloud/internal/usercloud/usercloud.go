// Package usercloud gives cloud/managed the user cloud file as
// cloud.ReadUserCloudFile reads it, with the content that it decoded. The
// reader of version 1 then reads the same bytes, and a change of the file
// between two reads cannot mix the keys of two versions of it.
package usercloud

// File is the result of cloud.ReadUserCloudFile and its content. Data is
// nil when no file exists.
type File struct {
	Path       string
	Tenant     string
	KeyStorage string
	EndpointID string
	Data       []byte
}

// Read reads the user cloud file once. Package cloud sets it.
var Read func() (File, error)
