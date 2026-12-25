package main

import (
	"context"
	"database/sql"
	"log"

	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/jackc/pgx/v5/pgxpool"
)

// script to update database when schema change and calculated columns are added
// These scripts are removed when no longer needed (after 2 releases of the change)

func UpdateScripts(dbpool *pgxpool.Pool) error {
	err := UpdateSourceConfig(dbpool)
	if err != nil {
		return err
	}
	// . . .
	return err
}

type SCUpdate struct {
	key        int
	domainKeys []string
}

func UpdateSourceConfig(dbpool *pgxpool.Pool) error {
	log.Println("*** Running update db script: UpdateSourceConfig")
	updateList := make([]SCUpdate, 0)

	stmt := "SELECT key, object_type, domain_keys_json FROM jetsapi.source_config"
	rows, err := dbpool.Query(context.Background(), stmt)
	if err != nil {
		return err
	}
	defer rows.Close()
	var key int
	var objectType string
	var domainKeysJson sql.NullString

	for rows.Next() {
		// scan the row
		if err = rows.Scan(&key, &objectType, &domainKeysJson); err != nil {
			return err
		}
		var domainKeys []string

		if !domainKeysJson.Valid {
			domainKeys = []string{objectType}
		} else {
			if domainKeys, err = schema.SourceConfigDomainKeys(objectType, domainKeysJson.String); err != nil {
				return err
			}
		}
		updateList = append(updateList, SCUpdate{key: key, domainKeys: domainKeys})
	}

	// Update db with domain keys
	stmt = "UPDATE jetsapi.source_config SET domain_keys = $1 WHERE key = $2"
	for _, scUpdate := range updateList {
		_, err = dbpool.Exec(context.Background(), stmt, scUpdate.domainKeys, scUpdate.key)
		if err != nil {
			return err
		}
	}
	return nil
}
