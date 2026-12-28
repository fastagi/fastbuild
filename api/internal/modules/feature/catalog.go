package feature

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

const (
	maxFlagDefinitions      = 128
	maxFlagNameBytes        = 96
	maxFlagDescriptionBytes = 240
	rolloutBuckets          = 100
)

var flagNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*(?:\.[a-z][a-z0-9]*(?:_[a-z0-9]+)*)*$`)

// Definition is one immutable code-owned boolean feature flag.
type Definition struct {
	Name        string
	Description string
	Default     domain.FeatureRule
}

// Off, On, and Percentage build the default rule of a definition.
func Off() domain.FeatureRule { return domain.FeatureRule{Kind: domain.FeatureRuleOff} }

// On enables a flag for every subject that has no override.
func On() domain.FeatureRule { return domain.FeatureRule{Kind: domain.FeatureRuleOn} }

// Percentage enables a flag for a stable share (0-100) of users, or of organizations when the
// user is unknown.
func Percentage(percent int) domain.FeatureRule {
	return domain.FeatureRule{Kind: domain.FeatureRulePercentage, Percentage: percent}
}

// Catalog is a finite validated registry of feature flag definitions.
type Catalog struct {
	ordered []Definition
	byName  map[string]Definition
}

// NewDefaultCatalog returns the starter definitions. FastBuild ships none: a flag belongs to the
// product behavior it gates. A downstream project lists its definitions here.
func NewDefaultCatalog() (*Catalog, error) {
	return NewCatalog(
	// Definition{Name: "billing.new_checkout", Description: "New checkout flow.", Default: Percentage(10)},
	)
}

// NewCatalog validates a complete immutable definition snapshot. An empty catalog is valid.
func NewCatalog(definitions ...Definition) (*Catalog, error) {
	if len(definitions) > maxFlagDefinitions {
		return nil, fmt.Errorf("feature flag catalog exceeds %d definitions", maxFlagDefinitions)
	}
	catalog := &Catalog{
		ordered: make([]Definition, 0, len(definitions)),
		byName:  make(map[string]Definition, len(definitions)),
	}
	for _, candidate := range definitions {
		definition, err := validateDefinition(candidate)
		if err != nil {
			return nil, err
		}
		if _, exists := catalog.byName[definition.Name]; exists {
			return nil, fmt.Errorf("feature flag %s is defined more than once", definition.Name)
		}
		catalog.byName[definition.Name] = definition
		catalog.ordered = append(catalog.ordered, definition)
	}
	return catalog, nil
}

// Definitions returns the definitions in declaration order.
func (c *Catalog) Definitions() []Definition {
	if c == nil {
		return nil
	}
	return append([]Definition(nil), c.ordered...)
}

// Definition returns one definition by flag name.
func (c *Catalog) Definition(name string) (Definition, bool) {
	if c == nil {
		return Definition{}, false
	}
	definition, ok := c.byName[name]
	return definition, ok
}

func validateDefinition(definition Definition) (Definition, error) {
	if len(definition.Name) == 0 || len(definition.Name) > maxFlagNameBytes ||
		!flagNamePattern.MatchString(definition.Name) {
		return Definition{}, fmt.Errorf("feature flag name %q is invalid", definition.Name)
	}
	definition.Description = strings.TrimSpace(definition.Description)
	if len(definition.Description) > maxFlagDescriptionBytes {
		return Definition{}, fmt.Errorf("feature flag %s description exceeds %d bytes",
			definition.Name, maxFlagDescriptionBytes)
	}
	switch definition.Default.Kind {
	case domain.FeatureRuleOff, domain.FeatureRuleOn:
		if definition.Default.Percentage != 0 {
			return Definition{}, fmt.Errorf("feature flag %s sets a percentage on an %s rule",
				definition.Name, definition.Default.Kind)
		}
	case domain.FeatureRulePercentage:
		if definition.Default.Percentage < 0 || definition.Default.Percentage > rolloutBuckets {
			return Definition{}, fmt.Errorf("feature flag %s percentage %d is outside 0-100",
				definition.Name, definition.Default.Percentage)
		}
	default:
		return Definition{}, fmt.Errorf("feature flag %s has no default rule", definition.Name)
	}
	return definition, nil
}

// rolloutBucket places one scope ID in a stable bucket in [0, 100) for one flag. The bucket depends
// only on the flag name and the ID, so it is the same in every process and release, and each flag
// selects a different slice of the population.
func rolloutBucket(flag string, scopeID uint) int {
	digest := sha256.Sum256([]byte(flag + ":" + strconv.FormatUint(uint64(scopeID), 10)))
	return int(binary.BigEndian.Uint64(digest[:8]) % rolloutBuckets)
}

// defaultEnabled applies a code-defined rule to a subject that has no override. A percentage is
// bucketed on the user, else on the organization; with neither it is on only at 100.
func defaultEnabled(definition Definition, subject domain.FeatureSubject) bool {
	switch definition.Default.Kind {
	case domain.FeatureRuleOn:
		return true
	case domain.FeatureRulePercentage:
		percent := definition.Default.Percentage
		if percent <= 0 {
			return false
		}
		if percent >= rolloutBuckets {
			return true
		}
		scopeID := subject.UserID
		if scopeID == 0 {
			scopeID = subject.OrganizationID
		}
		if scopeID == 0 {
			return false
		}
		return rolloutBucket(definition.Name, scopeID) < percent
	default:
		return false
	}
}
