package main

import (
	"log"
	"os"
	"strconv"
	"time"
)

// vaultLockWait is how long `serve` waits for another process to release the
// vault before giving up. A rolling deployment can briefly run the outgoing and
// incoming container at once; without a wait the incoming one exits instantly,
// the orchestrator keeps the outgoing task alive, and every deploy silently
// serves the old build. Other commands do not wait, so the CLI stays snappy.
const vaultLockWait = 90 * time.Second

// lockVault takes the exclusive vault lock, retrying until wait elapses.
func lockVault(path string, wait time.Duration) (func(), error) {
	release, err := tryLockVault(path)
	if err == nil || wait <= 0 {
		return release, err
	}
	log.Printf("Vault masih dipegang proses lain; menunggu maksimal %s.", wait)
	deadline := time.Now().Add(wait)
	for {
		time.Sleep(time.Second)
		release, err = tryLockVault(path)
		if err == nil {
			log.Print("Vault didapat; melanjutkan start.")
			return release, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
	}
}

// serveLockWait allows an operator to shorten or disable the wait.
func serveLockWait() time.Duration {
	raw := os.Getenv("PLN_VAULT_LOCK_WAIT")
	if raw == "" {
		return vaultLockWait
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs < 0 {
		return vaultLockWait
	}
	return time.Duration(secs) * time.Second
}
