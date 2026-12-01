package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/yuzi-co/btproxy/internal/api"
)

// keyRestartDelay leaves time for the answer to reach Home Assistant before the restart that applies a key it set.
const keyRestartDelay = time.Second

// keyStore saves an API encryption key Home Assistant sets, with -encryption-provision: to the key file if one is
// named, else to the settings file. The proxy reads it from there when it restarts.
type keyStore struct {
	file   string // -encryption-key-file
	config string // the settings file, when there is no key file
}

// keySetup reads the API key and decides where a key from Home Assistant goes. A nil store refuses keys from
// Home Assistant: without -encryption-provision, or with a key given by -encryption-key on the command line or by
// $BTPROXY_ENCRYPTION_KEY, which the proxy cannot change. Then fixed says why.
func (a *app) keySetup() (key []byte, store *keyStore, fixed string, err error) {
	provision := a.boolean("encryption-provision")
	file := a.str("encryption-key-file")
	env := os.Getenv("BTPROXY_ENCRYPTION_KEY")
	// With provisioning, a key file that does not exist yet is where the first key goes.
	key, err = encryptionKey(a.str("encryption-key"), file, env, provision)
	if err != nil || !provision {
		return key, nil, "", err
	}
	switch {
	case !api.Encryption:
		return nil, nil, "", errors.New("-encryption-provision is set, but this build has no encryption (built with -tags nonoise)")
	case a.cmdline["encryption-key"]:
		return key, nil, "the key is given by -encryption-key on the command line", nil
	case env != "" && a.str("encryption-key") == "" && (file == "" || !fileHasKey(file)):
		return key, nil, "the key is given by $BTPROXY_ENCRYPTION_KEY", nil
	case file != "":
		return key, &keyStore{file: file}, "", nil
	case a.configPath != "":
		return key, &keyStore{config: a.configPath}, "", nil
	}
	return nil, nil, "", errors.New("-encryption-provision needs -encryption-key-file or a settings file (-config) to save the key in")
}

// fileHasKey tells whether the key file holds something, so that the key comes from it.
func fileHasKey(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && len(bytes.TrimSpace(b)) > 0
}

// save stores key, or removes the stored one for nil.
func (k *keyStore) save(key []byte) error {
	if k.file != "" {
		return writeKeyFile(k.file, key)
	}
	m, err := loadConfig(k.config)
	if err != nil {
		return err
	}
	if key == nil {
		delete(m, "encryption-key")
	} else {
		m["encryption-key"] = base64.StdEncoding.EncodeToString(key)
	}
	return saveConfig(k.config, m)
}

// writeKeyFile writes the key in base64 through a temporary file readable by its owner only, or removes the file
// for nil.
func writeKeyFile(path string, key []byte) error {
	if key == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	tmp := path + ".tmp"
	os.Remove(tmp) // left by a crash, possibly with other permissions
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = protectFile(tmp)
	if err == nil {
		_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// setKey is api.Config.SetKey: it saves the key and restarts the proxy, which then reads it.
func (a *app) setKey(store *keyStore) func([]byte) error {
	return func(key []byte) error {
		if err := store.save(key); err != nil {
			return err
		}
		time.AfterFunc(keyRestartDelay, func() { a.stop("encryption key changed by a client", true) })
		return nil
	}
}
