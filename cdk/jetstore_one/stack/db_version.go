package stack

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
)

// DefaultDbVersion is the Aurora PostgreSQL engine version of a new cluster when
// JETS_DB_VERSION is not set. It was the switch's default before the version became free form.
const DefaultDbVersion = "15.10"

// DbClusterName is the construct name of the Aurora cluster; the cluster identifier is
// props.MkId(DbClusterName), which is what LookupDbEngineVersion is given.
const DbClusterName = "jetstoreDb"

// DbVersion is an Aurora PostgreSQL engine version, major.minor, as RDS reports it ("15.10").
type DbVersion struct {
	Major int
	Minor int
}

func (v DbVersion) String() string {
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// MajorString is the major version alone, which names the parameter group family.
func (v DbVersion) MajorString() string {
	return strconv.Itoa(v.Major)
}

// Less reports whether v is an older engine version than o.
func (v DbVersion) Less(o DbVersion) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	return v.Minor < o.Minor
}

var dbVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)$`)

// ParseDbVersion reads an Aurora PostgreSQL engine version, major.minor, such as 15.10.
func ParseDbVersion(s string) (DbVersion, error) {
	m := dbVersionRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return DbVersion{}, fmt.Errorf("'%s' is not an Aurora PostgreSQL engine version, expecting major.minor such as 15.10", s)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return DbVersion{Major: major, Minor: minor}, nil
}

// ResolveDbVersion decides the engine version the stack declares.
//
// requested is JETS_DB_VERSION (empty for DefaultDbVersion) and current is the version the
// deployed cluster runs (empty when there is no cluster yet, or it could not be read).
// Aurora upgrades a cluster's minor version on its own (AutoMinorVersionUpgrade), and when a
// minor version reaches its end of support, so the deployed cluster can be ahead of
// JETS_DB_VERSION. CloudFormation refuses to take a cluster to a lower version, so the stack
// never declares one: JETS_DB_VERSION is a floor, and the higher of the two is declared.
// A requested version above the current one is an upgrade, minor or major, made by the deployment.
//
// The message, when not empty, says that the current version was kept and why, for the deploy log.
func ResolveDbVersion(requested, current string) (version DbVersion, message string, err error) {
	if requested == "" {
		requested = DefaultDbVersion
	}
	version, err = ParseDbVersion(requested)
	if err != nil {
		return DbVersion{}, "", fmt.Errorf("invalid value for JETS_DB_VERSION: %v", err)
	}
	if current == "" {
		return version, "", nil
	}
	cur, err := ParseDbVersion(current)
	if err != nil {
		return DbVersion{}, "", fmt.Errorf("the database cluster reports engine version '%s': %v", current, err)
	}
	if version.Less(cur) {
		return cur, fmt.Sprintf(
			"the database cluster runs engine version %s, above JETS_DB_VERSION %s: declaring %s, since a cluster cannot be taken to a lower version",
			cur, version, cur), nil
	}
	return version, "", nil
}

// LookupDbEngineVersion returns the engine version of the Aurora cluster clusterId in region,
// or "" when no such cluster exists (a first deployment).
// An error means the version could not be read (no credentials, no rds:DescribeDBClusters).
func LookupDbEngineVersion(region, clusterId string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return "", fmt.Errorf("while loading the aws configuration: %v", err)
	}
	// RDS keeps identifiers in lower case
	id := strings.ToLower(clusterId)
	out, err := rds.NewFromConfig(cfg).DescribeDBClusters(ctx, &rds.DescribeDBClustersInput{
		DBClusterIdentifier: &id,
	})
	if err != nil {
		var notFound *rdstypes.DBClusterNotFoundFault
		if errors.As(err, &notFound) {
			return "", nil
		}
		return "", fmt.Errorf("while describing the database cluster %s: %v", id, err)
	}
	if len(out.DBClusters) == 0 || out.DBClusters[0].EngineVersion == nil {
		return "", nil
	}
	return *out.DBClusters[0].EngineVersion, nil
}

var maintenanceWindowRe = regexp.MustCompile(`^(mon|tue|wed|thu|fri|sat|sun):([01]\d|2[0-3]):[0-5]\d-(mon|tue|wed|thu|fri|sat|sun):([01]\d|2[0-3]):[0-5]\d$`)

// ValidateMaintenanceWindow checks JETS_DB_MAINTENANCE_WINDOW, in RDS's format
// ddd:hh24:mi-ddd:hh24:mi, in UTC, such as sun:07:00-sun:07:30. RDS requires at least 30 minutes.
func ValidateMaintenanceWindow(w string) error {
	if !maintenanceWindowRe.MatchString(strings.ToLower(w)) {
		return fmt.Errorf("invalid value for JETS_DB_MAINTENANCE_WINDOW: '%s', expecting ddd:hh24:mi-ddd:hh24:mi in UTC, such as sun:07:00-sun:07:30", w)
	}
	return nil
}
