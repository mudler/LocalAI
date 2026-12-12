package config

// WithBlobCacheSizeMiB sets the limit of the local cache of file contents;
// 0 is automatic and -1 is off.
func WithBlobCacheSizeMiB(mib int) AppOption {
	return func(o *ApplicationConfig) { o.BlobCacheSizeMiB = max(mib, -1) }
}

// WithBlobCachePath sets the folder of the blob cache. Empty keeps the
// default on the local disk.
func WithBlobCachePath(path string) AppOption {
	return func(o *ApplicationConfig) { o.BlobCachePath = path }
}
