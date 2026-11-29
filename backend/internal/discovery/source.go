package discovery

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/VitaliAndrushkevich/pulse/internal/crypto"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
)

// Source is a decoded discovery source ready to scan. ExternalID is the
// decrypted STS external id; it must never be logged or returned by an API.
type Source struct {
	ID           uuid.UUID
	Name         string
	Enabled      bool
	Mode         string
	CredentialID uuid.UUID
	RoleARN      string
	ExternalID   string
	Regions      []string
	LBTypes      []string
	Schemes      []string
	Include      []TagFilter
	Exclude      []TagFilter
	ScanInterval int
	MaxMonitors  int
	Template     Template
	// AllowHostTag honours the load balancer pulse:host tag (off by default).
	AllowHostTag bool
}

// SourceFromRow decodes a stored row. decrypt may be nil when the row has no
// external id.
func SourceFromRow(row db.DiscoverySource, decrypt func([]byte) ([]byte, error)) (Source, error) {
	s := Source{
		ID: row.ID, Name: row.Name, Enabled: row.Enabled, Mode: row.Mode, CredentialID: row.AwsCredentialID,
		Regions: row.Regions, LBTypes: row.LbTypes, Schemes: row.Schemes,
		ScanInterval: int(row.ScanIntervalSeconds), MaxMonitors: int(row.MaxMonitors), AllowHostTag: row.AllowHostTag,
	}
	if row.RoleArn != nil {
		s.RoleARN = *row.RoleArn
	}
	if len(row.ExternalIDEnc) > 0 {
		if decrypt == nil {
			return Source{}, errors.New("discovery: cannot decrypt external id")
		}
		plain, err := decrypt(row.ExternalIDEnc)
		if err != nil {
			return Source{}, errors.New("discovery: cannot decrypt external id")
		}
		s.ExternalID = string(plain)
	}
	var err error
	if s.Include, err = decodeFilters(row.IncludeTags); err != nil {
		return Source{}, err
	}
	if s.Exclude, err = decodeFilters(row.ExcludeTags); err != nil {
		return Source{}, err
	}
	if s.Template, err = ParseTemplate(row.MonitorTemplate); err != nil {
		return Source{}, err
	}
	return s, nil
}

func decodeFilters(raw json.RawMessage) ([]TagFilter, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var f []TagFilter
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, errors.New("discovery: stored tag filters are invalid")
	}
	return f, nil
}

// ScanConfig is the per-region scan configuration of the source.
func (s Source) ScanConfig() ScanConfig {
	return ScanConfig{LBTypes: s.LBTypes, Schemes: s.Schemes, Include: s.Include, Exclude: s.Exclude, Template: s.Template, AllowHostTag: s.AllowHostTag}
}

// RotateExternalID re-encrypts a stored external id for key rotation.
func RotateExternalID(enc, oldKey, newKey []byte) ([]byte, error) {
	plain, err := crypto.Decrypt(oldKey, enc)
	if err != nil {
		return nil, errors.New("cannot decrypt external id with the old key")
	}
	out, err := crypto.Encrypt(newKey, plain)
	for i := range plain {
		plain[i] = 0
	}
	if err != nil {
		return nil, errors.New("cannot encrypt external id with the new key")
	}
	return out, nil
}
