package auth

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/uuidspelling"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

type appConfig struct{}

func (appConfig) Name() string { return "auth" }

//go:embed migrations/*.sql
var authMigrationFiles embed.FS

func (appConfig) MigrationFS() fs.FS {
	files, err := fs.Sub(authMigrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}

// App registers default auth migrations with a project.
var App appConfig

type groupModel struct {
	bun.BaseModel `bun:"table:auth_groups,alias:g"`
	ID            string `bun:"id,pk,type:uuid,nullzero,default:gen_random_uuid()"`
	Name          string `bun:"name,unique,notnull"`
}

type permissionModel struct {
	bun.BaseModel `bun:"table:auth_permissions,alias:p"`
	ID            string `bun:"id,pk,type:uuid,nullzero,default:gen_random_uuid()"`
	Identity      string `bun:"identity,unique,notnull"`
}

// UserCreatedHook runs inside the transaction that inserts a new user, after
// the user row exists. The transaction is the one argument a hook may use for
// database access: a hook that reaches for the pool instead will wait on a
// connection the transaction holds (SQLite is configured with exactly one),
// and its writes would survive a rollback of the user. A hook error rolls the
// user row back and is returned by Manager.CreateUser.
type UserCreatedHook func(ctx context.Context, tx bun.IDB, user *User) error

// StoreOption configures a BunStore when it is built.
type StoreOption func(*BunStore)

// WithUserCreatedHook registers a hook that runs, in registration order,
// inside the user-creation transaction. A nil hook is ignored.
func WithUserCreatedHook(hook UserCreatedHook) StoreOption {
	return func(store *BunStore) {
		if hook != nil {
			store.hooks = append(store.hooks, hook)
		}
	}
}

// BunStore is GoDjangGo's default Bun-backed auth store.
type BunStore struct {
	db      *bun.DB
	idb     bun.IDB
	dialect string
	hooks   []UserCreatedHook
}

// NewBunStore builds the default store. Hooks are fixed here, when the store
// is built, so every place a project builds a store decides for itself
// whether users it creates get the project's side effects.
func NewBunStore(db *database.DB, options ...StoreOption) *BunStore {
	store := &BunStore{db: db.Bun(), idb: db.Bun(), dialect: db.Dialect()}
	for _, option := range options {
		if option != nil {
			option(store)
		}
	}
	return store
}

// InsertUser inserts the user and runs every user-created hook in one
// transaction. Without hooks, on a store that is not in a transaction, it is a
// single insert. Inside a transaction opened by RunInTx the work runs in a
// savepoint, so a creation that fails removes the user row without aborting the
// caller's transaction, also when it failed because ctx ended.
func (store *BunStore) InsertUser(ctx context.Context, user *User) error {
	if len(store.hooks) == 0 && !store.inTx() {
		return store.insertUser(ctx, store.idb, user)
	}
	run := func(ctx context.Context, tx bun.IDB) error {
		if err := store.insertUser(ctx, tx, user); err != nil {
			return err
		}
		for _, hook := range store.hooks {
			if err := hook(ctx, tx, user); err != nil {
				return err
			}
		}
		return nil
	}
	// On the pool this opens a transaction; on a transaction it opens a
	// savepoint, so the caller's transaction survives a failed creation. On
	// PostgreSQL the transaction is READ COMMITTED whatever the database's
	// default_transaction_isolation is: a hook reads before the user row is
	// committed (the personal-organization hook reads the taken slugs), and
	// under SERIALIZABLE two concurrent creations then fail with 40001, which
	// nothing inside the transaction can retry.
	var options *sql.TxOptions
	if store.dialect != "sqlite" {
		options = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err := store.runInTx(ctx, options, func(ctx context.Context, tx bun.Tx) error {
		return run(ctx, tx)
	})
	if err != nil && store.dialect != "sqlite" {
		// The row was rolled back; do not leave the generated id behind.
		user.ID = ""
	}
	return err
}

func (store *BunStore) insertUser(ctx context.Context, idb bun.IDB, user *User) error {
	if store.dialect == "sqlite" && user.ID == "" {
		user.ID = uuid.NewString()
	}
	_, err := idb.NewInsert().
		Model(user).
		Returning("id").
		Exec(ctx)
	return err
}

// holdsNUL reports whether a lookup value contains a NUL byte. A query with one
// fails, for writes as well as lookups, so no row of this store holds one and
// the lookup matches nothing. Answering that keeps junk input a wrong-credentials
// answer instead of a server error.
func holdsNUL(value string) bool {
	return strings.IndexByte(value, 0) >= 0
}

func (store *BunStore) UserByUsername(ctx context.Context, username string) (*User, error) {
	if holdsNUL(username) {
		return nil, ErrUserNotFound
	}
	user := new(User)
	err := store.idb.NewSelect().
		Model(user).
		Where("username = ?", username).
		Scan(ctx)
	return store.finishUserLookup(ctx, user, err)
}

// UserByID finds the user whose id is the UUID that id spells: as 8-4-4-4-12,
// that in "{}" or behind "urn:uuid:", or as 32 hex digits, in either case. Text
// that is not a UUID is the id of nobody.
func (store *BunStore) UserByID(ctx context.Context, id string) (*User, error) {
	canonical, ok := uuidspelling.Canonical(id)
	if !ok {
		return nil, ErrUserNotFound
	}
	user := new(User)
	query := store.idb.NewSelect().Model(user)
	if store.dialect == "sqlite" {
		// An id is text there, so a row holds the spelling it was inserted with.
		query = query.Where("id IN (?, ?)", canonical, id)
	} else {
		query = query.Where("id = ?", canonical)
	}
	return store.finishUserLookup(ctx, user, query.Scan(ctx))
}

// UsersByEmail finds the users whose address differs from email only in the
// case of ASCII letters. Both sides are folded by the database, so an address
// given as it is stored always matches. A returned user holds the address as it
// is stored.
func (store *BunStore) UsersByEmail(ctx context.Context, email string) ([]*User, error) {
	if holdsNUL(email) {
		return nil, nil
	}
	// lower() of SQLite folds ASCII only; the C collation makes PostgreSQL do
	// the same.
	sameAddress := `lower(email) = lower(?)`
	if store.dialect != "sqlite" {
		sameAddress = `lower(email COLLATE "C") = lower(? COLLATE "C")`
	}
	var users []*User
	if err := store.idb.NewSelect().
		Model(&users).
		Where(sameAddress, email).
		OrderExpr("id").
		Scan(ctx); err != nil {
		return nil, err
	}
	for _, user := range users {
		if err := store.loadUserAccess(ctx, user); err != nil {
			return nil, err
		}
	}
	return users, nil
}

func (store *BunStore) finishUserLookup(ctx context.Context, user *User, err error) (*User, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := store.loadUserAccess(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

func (store *BunStore) loadUserAccess(ctx context.Context, user *User) error {
	if err := store.idb.NewSelect().
		TableExpr("auth_permissions AS p").
		ColumnExpr("p.identity").
		Join("JOIN auth_user_permissions AS up ON up.permission_id = p.id").
		Where("up.user_id = ?", user.ID).
		OrderExpr("p.identity").
		Scan(ctx, &user.DirectPermissions); err != nil {
		return err
	}

	type groupPermissionRow struct {
		GroupName  string      `bun:"group_name"`
		Permission *Permission `bun:"permission"`
	}
	var rows []groupPermissionRow
	if err := store.idb.NewSelect().
		TableExpr("auth_groups AS g").
		ColumnExpr("g.name AS group_name").
		ColumnExpr("p.identity AS permission").
		Join("JOIN auth_user_groups AS ug ON ug.group_id = g.id").
		Join("LEFT JOIN auth_group_permissions AS gp ON gp.group_id = g.id").
		Join("LEFT JOIN auth_permissions AS p ON p.id = gp.permission_id").
		Where("ug.user_id = ?", user.ID).
		OrderExpr("g.name, p.identity").
		Scan(ctx, &rows); err != nil {
		return err
	}
	groups := make(map[string]*Group)
	var order []string
	for _, row := range rows {
		group, exists := groups[row.GroupName]
		if !exists {
			group = &Group{Name: row.GroupName}
			groups[row.GroupName] = group
			order = append(order, row.GroupName)
		}
		if row.Permission != nil {
			group.Permissions = append(group.Permissions, *row.Permission)
		}
	}
	for _, name := range order {
		user.Groups = append(user.Groups, *groups[name])
	}
	return nil
}

func (store *BunStore) UpdatePassword(ctx context.Context, user *User) error {
	result, err := store.idb.NewUpdate().
		Model(user).
		Column("password_hash").
		WherePK().
		Exec(ctx)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (store *BunStore) CreateGroup(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("godjango auth: group name is required")
	}
	model := &groupModel{Name: name}
	if store.dialect == "sqlite" {
		model.ID = uuid.NewString()
	}
	_, err := store.idb.NewInsert().
		Model(model).
		On("CONFLICT (name) DO NOTHING").
		Exec(ctx)
	return err
}

func (store *BunStore) CreatePermission(ctx context.Context, permission Permission) error {
	if !validPermission(permission) {
		return fmt.Errorf("godjango auth: invalid permission %q", permission)
	}
	model := &permissionModel{Identity: string(permission)}
	if store.dialect == "sqlite" {
		model.ID = uuid.NewString()
	}
	_, err := store.idb.NewInsert().
		Model(model).
		On("CONFLICT (identity) DO NOTHING").
		Exec(ctx)
	return err
}

func (store *BunStore) GrantUserPermission(
	ctx context.Context,
	userID string,
	permission Permission,
) error {
	result, err := store.idb.ExecContext(
		ctx,
		`INSERT INTO auth_user_permissions (user_id, permission_id)
		 SELECT ?, id FROM auth_permissions WHERE identity = ?
		 ON CONFLICT DO NOTHING`,
		userID,
		permission,
	)
	return requireAffectedOrExists(
		ctx,
		store.idb,
		result,
		err,
		`SELECT EXISTS (
			SELECT 1 FROM auth_user_permissions AS up
			JOIN auth_permissions AS p ON p.id = up.permission_id
			WHERE up.user_id = ? AND p.identity = ?
		)`,
		userID,
		permission,
	)
}

func (store *BunStore) AddUserToGroup(ctx context.Context, userID, groupName string) error {
	result, err := store.idb.ExecContext(
		ctx,
		`INSERT INTO auth_user_groups (user_id, group_id)
		 SELECT ?, id FROM auth_groups WHERE name = ?
		 ON CONFLICT DO NOTHING`,
		userID,
		groupName,
	)
	return requireAffectedOrExists(
		ctx,
		store.idb,
		result,
		err,
		`SELECT EXISTS (
			SELECT 1 FROM auth_user_groups AS ug
			JOIN auth_groups AS g ON g.id = ug.group_id
			WHERE ug.user_id = ? AND g.name = ?
		)`,
		userID,
		groupName,
	)
}

func (store *BunStore) GrantGroupPermission(
	ctx context.Context,
	groupName string,
	permission Permission,
) error {
	result, err := store.idb.ExecContext(
		ctx,
		`INSERT INTO auth_group_permissions (group_id, permission_id)
		 SELECT g.id, p.id
		 FROM auth_groups AS g, auth_permissions AS p
		 WHERE g.name = ? AND p.identity = ?
		 ON CONFLICT DO NOTHING`,
		groupName,
		permission,
	)
	return requireAffectedOrExists(
		ctx,
		store.idb,
		result,
		err,
		`SELECT EXISTS (
			SELECT 1 FROM auth_group_permissions AS gp
			JOIN auth_groups AS g ON g.id = gp.group_id
			JOIN auth_permissions AS p ON p.id = gp.permission_id
			WHERE g.name = ? AND p.identity = ?
		)`,
		groupName,
		permission,
	)
}

// RunInTx runs fn in one transaction on a store bound to it; the store keeps
// the user-created hooks. A store with no user-created hook opens the
// transaction with the database's default isolation, as it always did: nothing
// in it needs another level, and an application that sets
// default_transaction_isolation (SERIALIZABLE, say) for its own multi-statement
// logic keeps it. A store with a hook registered opens it READ COMMITTED on
// PostgreSQL whatever the default is, the same rule InsertUser applies when it
// opens the transaction itself (S3f): a user created inside it runs the hooks
// in a savepoint of this transaction, and a hook that reads before the user row
// is committed (the personal-organization hook reads the taken slugs) would
// otherwise fail with 40001 under a SERIALIZABLE default, which nothing inside
// the transaction can retry. SQLite takes no options.
//
// Called on a store that RunInTx handed out, it joins that transaction as a
// savepoint: a rollback of the outer transaction undoes the work of fn, and an
// error from fn undoes that work alone.
func (store *BunStore) RunInTx(
	ctx context.Context,
	fn func(context.Context, *BunStore) error,
) error {
	var options *sql.TxOptions
	if store.dialect != "sqlite" && len(store.hooks) > 0 {
		options = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	return store.runInTx(ctx, options, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, &BunStore{db: store.db, idb: tx, dialect: store.dialect, hooks: store.hooks})
	})
}

func (store *BunStore) inTx() bool {
	_, ok := store.idb.(bun.Tx)
	return ok
}

// runInTx runs fn in a transaction, or in a savepoint when the store is in one
// already, under ctx. options apply to a transaction; a savepoint has none.
func (store *BunStore) runInTx(
	ctx context.Context,
	options *sql.TxOptions,
	fn func(context.Context, bun.Tx) error,
) error {
	begin := ctx
	if store.inTx() {
		// Bun rolls a savepoint back under the context that opened it. Under a
		// context that has ended nothing is rolled back, and the outer
		// transaction keeps the work.
		begin = context.WithoutCancel(ctx)
	}
	// Bun hands fn the context of the transaction around a savepoint; the work
	// belongs to this call.
	return store.idb.RunInTx(begin, options, func(_ context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

func requireAffectedOrExists(
	ctx context.Context,
	idb bun.IDB,
	result sql.Result,
	err error,
	query string,
	args ...any,
) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var exists bool
		if err := idb.NewRaw(query, args...).Scan(ctx, &exists); err != nil {
			return err
		}
		if !exists {
			return errors.New("godjango auth: referenced access object not found")
		}
	}
	return nil
}
