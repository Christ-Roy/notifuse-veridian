package database

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/Notifuse/notifuse/internal/config"
)

// CreerBaseNommee crée une base workspace de nom dbName par le chemin normal : CREATE DATABASE, fermeture à PUBLIC
// (fiche 81), schéma et migrations Veridian. EnsureWorkspaceDatabaseExists s'en sert pour le nom canonique ; le retour
// d'un espace s'en sert pour sa base temporaire, puis la renomme.
func CreerBaseNommee(cfg *config.DatabaseConfig, dbName, workspaceID string) error {
	db, err := sql.Open("postgres", GetPostgresDSN(cfg))
	if err != nil {
		return fmt.Errorf("failed to connect to PostgreSQL server: %w", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Ping(); err != nil {
		return fmt.Errorf("failed to ping PostgreSQL server: %w", err)
	}
	// Use fmt.Sprintf for proper quoting of identifiers in SQL
	createDBQuery := fmt.Sprintf("CREATE DATABASE %s",
		// Proper quoting to prevent SQL injection
		strings.ReplaceAll(dbName, `"`, `""`))

	_, err = db.Exec(createDBQuery)
	if err != nil {
		return fmt.Errorf("failed to create workspace database: %w", err)
	}
	// === Veridian patch (09/11/2026, fiche 81) === base fermee a PUBLIC des sa creation.
	if err := restrictWorkspaceDatabase(db, dbName, cfg.User); err != nil {
		return err
	}

	// Connect to the new database to initialize schema
	wsDB, err := sql.Open("postgres", dsnBase(cfg, dbName))
	if err != nil {
		return fmt.Errorf("failed to connect to new workspace database: %w", err)
	}
	defer func() {
		_ = wsDB.Close()
	}()

	// Test the connection
	if err := wsDB.Ping(); err != nil {
		return fmt.Errorf("failed to ping new workspace database: %w", err)
	}

	// Initialize the workspace database schema
	if err := InitializeWorkspaceDatabase(wsDB); err != nil {
		return fmt.Errorf("failed to initialize workspace database schema: %w", err)
	}
	if err := initVeridianWorkspace(wsDB, workspaceID); err != nil {
		return err
	}
	return nil
}

// dsnBase : DSN d'une base nommée (même utilisateur, hôte et TLS que la base workspace canonique).
func dsnBase(cfg *config.DatabaseConfig, dbName string) string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=%s", cfg.User, cfg.Password, cfg.Host, cfg.Port, dbName, cfg.SSLMode)
}
