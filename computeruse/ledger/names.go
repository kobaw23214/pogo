package ledger

// RegisterNamed records the account-approved alias in the same transaction
// as the certificate. Existing lab ledgers do not require a destructive update.
func (s *Store) RegisterNamed(d Device, name, spki string) error {
	if !validID.MatchString(d.ID) || !validID.MatchString(d.Principal) || !validFingerprint.MatchString(d.Fingerprint) || !validFingerprint.MatchString(spki) || name == "" || len(name) > 160 {
		return errInvalid
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO devices(id,principal,fingerprint) VALUES(?,?,?)", d.ID, d.Principal, d.Fingerprint); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO device_names(device,name) VALUES(?,?)", d.ID, name); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO device_keys(device,spki) VALUES(?,?)", d.ID, spki); err != nil {
		return err
	}
	return tx.Commit()
}

// The pairing UI shows the public key hash the user checked. The transport
// separately pins the issued leaf certificate in devices.fingerprint.
type DisplayIdentity struct{ Name, Fingerprint string }

func (s *Store) DisplayIdentities(principal string) (map[string]DisplayIdentity, error) {
	rows, err := s.db.Query(`SELECT id,coalesce(n.name,''),coalesce(k.spki,d.fingerprint)
		FROM devices d LEFT JOIN device_names n ON n.device=d.id
		LEFT JOIN device_keys k ON k.device=d.id WHERE principal=? AND revoked=0`, principal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DisplayIdentity{}
	for rows.Next() {
		var id string
		var item DisplayIdentity
		if err := rows.Scan(&id, &item.Name, &item.Fingerprint); err != nil {
			return nil, err
		}
		out[id] = item
	}
	return out, rows.Err()
}
