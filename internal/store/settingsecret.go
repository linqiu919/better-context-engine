package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// secretSettings are the system_settings rows that hold model API keys.
// Reading accepts plaintext and ciphertext; what is written is chosen by
// Options.EncryptModelKeys, off by default because releases up to v0.5.2 would
// send a stored ciphertext to the model service as the key itself.
// model_api_key is the older shared key, still read as a fallback.
var secretSettings = []string{"embedding_api_key", "reranker_api_key", "enhancer_api_key", "model_api_key"}

// sealedSettings are always written encrypted: no release ever read them as
// plaintext.
var sealedSettings = []string{"oauth_client_secret", "linuxdo_client_secret", "notify_channels"}

func settingAAD(key string) string { return "system_setting:" + key }

// openSettings decrypts the secret settings in place.
func (c textCipher) openSettings(values map[string]string) error {
	for _, k := range slices.Concat(secretSettings, sealedSettings) {
		plain, err := c.decryptWithAAD(values[k], settingAAD(k), true)
		if err != nil && k == "linuxdo_client_secret" {
			// Copied from the environment without anyone asking, so a changed
			// key may only cost this login, not every setting.
			values[k] = ""
			continue
		}
		if err != nil {
			return fmt.Errorf("read setting %s (was BCE_ENCRYPTION_KEY changed?): %w", k, err)
		}
		if plain != "" {
			values[k] = plain
		}
	}
	return nil
}

// sealSetting returns the stored form of one setting.
func (c textCipher) sealSetting(key, value string, encrypt bool) (string, error) {
	if value != "" && (slices.Contains(sealedSettings, key) || encrypt && slices.Contains(secretSettings, key)) {
		return c.encryptWithAAD(value, settingAAD(key))
	}
	return value, nil
}

// convertSettings returns the secret settings whose stored form differs from
// the configured one, in the configured form.
func (c textCipher) convertSettings(ctx context.Context, q settingsQuerier, encrypt bool) (map[string]string, error) {
	stored, err := readStoredSettings(ctx, q)
	if err != nil {
		return nil, err
	}
	plain := map[string]string{}
	for _, k := range secretSettings {
		if v := stored[k]; v != "" {
			plain[k] = v
		}
	}
	if err := c.openSettings(plain); err != nil {
		return nil, err
	}
	for k, v := range plain {
		if strings.HasPrefix(stored[k], "enc:v") == encrypt {
			delete(plain, k)
			continue
		}
		if plain[k], err = c.sealSetting(k, v, encrypt); err != nil {
			return nil, err
		}
	}
	return plain, nil
}

type settingsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readStoredSettings(ctx context.Context, q settingsQuerier) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT key,value FROM system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (c textCipher) readSettings(ctx context.Context, q settingsQuerier) (map[string]string, error) {
	out, err := readStoredSettings(ctx, q)
	if err != nil {
		return nil, err
	}
	// No partial result: some callers ignore the error, and a ciphertext must
	// never be used as a key.
	if err := c.openSettings(out); err != nil {
		return nil, err
	}
	return out, nil
}

// setModelKeyEncryption chooses the stored form of model API keys and converts
// the existing ones to it. Call it once, before the store is used.
func (p *Postgres) setModelKeyEncryption(ctx context.Context, encrypt bool) error {
	p.encryptModelKeys = encrypt
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE system_settings IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	changed, err := p.convertSettings(ctx, tx, encrypt)
	if err != nil {
		return err
	}
	for k, v := range changed {
		if _, err := tx.ExecContext(ctx, `UPDATE system_settings SET value=$2 WHERE key=$1`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) setModelKeyEncryption(ctx context.Context, encrypt bool) error {
	s.encryptModelKeys = encrypt
	return s.write(ctx, func(tx *sql.Tx) error {
		changed, err := s.convertSettings(ctx, tx, encrypt)
		if err != nil {
			return err
		}
		for k, v := range changed {
			if _, err := sqliteExec(ctx, tx, `UPDATE system_settings SET value=?2 WHERE key=?1`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}
