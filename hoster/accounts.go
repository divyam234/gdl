package hoster

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

const OptionKeyAccounts = "gdl-hoster-accounts"
const MaskedSecret = "********"

// Account stores credentials / API keys / cookies for a filehoster or Debrid provider.
type Account struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"` // realdebrid, alldebrid, torbox, premiumize, 1fichier, mega, gofile, pixeldrain, github, etc.
	Label       string `json:"label"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	APIKey      string `json:"apiKey,omitempty"`
	Cookies     string `json:"cookies,omitempty"`
	Enabled     bool   `json:"enabled"`
	Status      string `json:"status,omitempty"`      // valid, invalid, unchecked
	QuotaInfo   string `json:"quotaInfo,omitempty"`   // human-readable expiry/quota
	LastChecked int64  `json:"lastChecked,omitempty"` // unix seconds
}

// AccountManager manages persisted hoster and Debrid accounts.
type AccountManager struct {
	mu       sync.RWMutex
	accounts []Account
}

// NewAccountManager creates an empty AccountManager.
func NewAccountManager() *AccountManager {
	return &AccountManager{}
}

// List returns all accounts with sensitive fields (Password, APIKey, Cookies) masked.
func (m *AccountManager) List() []Account {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Account, len(m.accounts))
	for i, a := range m.accounts {
		out[i] = maskAccount(a)
	}
	return out
}

func maskAccount(a Account) Account {
	if a.Password != "" {
		a.Password = MaskedSecret
	}
	if a.APIKey != "" {
		a.APIKey = MaskedSecret
	}
	if a.Cookies != "" {
		a.Cookies = MaskedSecret
	}
	return a
}

// GetRaw returns the unmasked account by ID (internal use only).
func (m *AccountManager) GetRaw(id string) (Account, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, a := range m.accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// FindEnabledByProvider returns the first enabled account matching provider (case-insensitive).
func (m *AccountManager) FindEnabledByProvider(provider string) (Account, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, a := range m.accounts {
		if a.Enabled && strings.ToLower(strings.TrimSpace(a.Provider)) == p {
			return a, true
		}
	}
	return Account{}, false
}

// EnabledDebridAccounts returns all enabled accounts belonging to Debrid providers.
func (m *AccountManager) EnabledDebridAccounts() []Account {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Account
	for _, a := range m.accounts {
		if !a.Enabled {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(a.Provider)) {
		case "realdebrid", "alldebrid", "torbox", "premiumize":
			out = append(out, a)
		}
	}
	return out
}

// Save inserts or updates an account, preserving existing secrets if MaskedSecret is passed.
func (m *AccountManager) Save(a Account) (Account, error) {
	a.Provider = strings.ToLower(strings.TrimSpace(a.Provider))
	a.Label = strings.TrimSpace(a.Label)
	if a.Provider == "" {
		return Account{}, fmt.Errorf("provider is required")
	}
	if a.Label == "" {
		a.Label = a.Provider
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(a.ID) == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		a.ID = "acct-" + hex.EncodeToString(b[:])
		if a.Status == "" {
			a.Status = "unchecked"
		}
		m.accounts = append(m.accounts, a)
		return maskAccount(a), nil
	}

	for i := range m.accounts {
		if m.accounts[i].ID == a.ID {
			prev := m.accounts[i]
			if a.Password == MaskedSecret {
				a.Password = prev.Password
			}
			if a.APIKey == MaskedSecret {
				a.APIKey = prev.APIKey
			}
			if a.Cookies == MaskedSecret {
				a.Cookies = prev.Cookies
			}
			if a.Status == "" {
				a.Status = prev.Status
			}
			if a.QuotaInfo == "" {
				a.QuotaInfo = prev.QuotaInfo
			}
			if a.LastChecked == 0 {
				a.LastChecked = prev.LastChecked
			}
			m.accounts[i] = a
			return maskAccount(a), nil
		}
	}

	m.accounts = append(m.accounts, a)
	return maskAccount(a), nil
}

// UpdateStatus updates the verification status & quota info of an existing account.
func (m *AccountManager) UpdateStatus(id, status, quotaInfo string, checkedAt int64) (Account, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.accounts {
		if m.accounts[i].ID == id {
			m.accounts[i].Status = status
			m.accounts[i].QuotaInfo = quotaInfo
			m.accounts[i].LastChecked = checkedAt
			return maskAccount(m.accounts[i]), true
		}
	}
	return Account{}, false
}

// Delete removes an account by ID.
func (m *AccountManager) Delete(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.accounts {
		if m.accounts[i].ID == id {
			m.accounts = append(m.accounts[:i], m.accounts[i+1:]...)
			return true
		}
	}
	return false
}

// LoadFromOptions restores persisted accounts from SQLite options.
func (m *AccountManager) LoadFromOptions(opts map[string]string) {
	raw, ok := opts[OptionKeyAccounts]
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var list []Account
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return
	}
	m.mu.Lock()
	m.accounts = list
	m.mu.Unlock()
}

// SaveToOptions serializes accounts for SQLite persistence.
func (m *AccountManager) SaveToOptions() map[string]string {
	m.mu.RLock()
	b, _ := json.Marshal(m.accounts)
	m.mu.RUnlock()
	return map[string]string{
		OptionKeyAccounts: string(b),
	}
}
