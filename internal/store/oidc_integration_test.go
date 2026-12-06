package store

import (
	"context"
	"errors"
	"git.hanada.info/tamersunion/danmaku/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"strings"
	"testing"
)

func TestOIDCAutomaticBinding(t *testing.T) {
	dsn := os.Getenv("DANMAKU_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	uuid, err := randomUUID()
	if err != nil {
		t.Fatal(err)
	}
	schema := "oidc_test_" + strings.ReplaceAll(uuid, "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo := Postgres{pool: pool}
	if err = repo.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	cas := domain.CASProfile{UserName: "Alice", Subject: "original-cas"}
	user, _, err := repo.UpsertCASUser(ctx, cas, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	oid := domain.CASProfile{UserName: "Alice", Provider: "oidc", Subject: "oidc:subject"}
	differentCase := oid
	differentCase.UserName = "alice"
	if _, _, err = repo.UpsertCASUser(ctx, differentCase, 3, true); !errors.Is(err, ErrCASIdentityConflict) {
		t.Fatalf("case collision: %v", err)
	}
	for _, p := range []domain.CASProfile{oid, cas, oid} {
		got, created, err := repo.UpsertCASUser(ctx, p, 3, false)
		if err != nil || created || got.ID != user.ID || got.Role != 2 || *got.CASSubject != cas.Subject {
			t.Fatalf("lost identity: %+v %v %v", got, created, err)
		}
	}
	other := oid
	other.Subject = "different"
	if _, _, err = repo.UpsertCASUser(ctx, other, 3, true); !errors.Is(err, ErrCASIdentityConflict) {
		t.Fatalf("rebound: %v", err)
	}
	if _, err = repo.SetUserEnabled(ctx, user.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = repo.UpsertCASUser(ctx, oid, 3, true); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	fresh := domain.CASProfile{Provider: "oidc", UserName: "Bob", Subject: "oidc:bob"}
	got, created, err := repo.UpsertCASUser(ctx, fresh, 3, true)
	if err != nil || !created || got.CASSubject != nil || got.Role != 3 {
		t.Fatalf("new user: %+v %v", got, err)
	}
}
