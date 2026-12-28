package store

import (
	"context"
	"strings"
)

// Options selects and configures a storage backend.
type Options struct {
	// DatabaseURL picks the backend: empty = in-memory, "sqlite:..." = SQLite,
	// anything else (URL or key=value DSN) = PostgreSQL.
	DatabaseURL   string
	EncryptionKey string
	// EncryptModelKeys stores model API keys encrypted; Open converts the
	// existing ones either way, so turning it off prepares a downgrade.
	EncryptModelKeys bool
	// BlobCacheMB is the in-process blob/chunk cache budget; <= 0 uses the
	// backend's default.
	BlobCacheMB int
}

// IsSQLite reports whether the database URL selects the SQLite backend.
func IsSQLite(databaseURL string) bool { return strings.HasPrefix(databaseURL, sqliteScheme) }

// Open connects the backend DatabaseURL selects.
func Open(ctx context.Context, o Options) (Store, error) {
	switch {
	case o.DatabaseURL == "":
		return NewMemory(), nil
	case IsSQLite(o.DatabaseURL):
		s, err := NewSQLite(ctx, o.DatabaseURL, o.EncryptionKey, o.BlobCacheMB)
		if err != nil {
			return nil, err
		}
		if err := s.setModelKeyEncryption(ctx, o.EncryptModelKeys); err != nil {
			s.Close()
			return nil, err
		}
		return s, nil
	default:
		p, err := NewPostgres(ctx, o.DatabaseURL, o.EncryptionKey, o.BlobCacheMB)
		if err != nil {
			return nil, err
		}
		if err := p.setModelKeyEncryption(ctx, o.EncryptModelKeys); err != nil {
			p.Close()
			return nil, err
		}
		return p, nil
	}
}
