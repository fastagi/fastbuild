package commands

import "strings"

// Templates for `make:module --scope=user`: every read and write of the generated starter is
// confined to the signed-in user, and the generated tests prove it.

const userScopedDomainTemplate = `package domain

import (
	"context"
	"time"
)

// {{.ModelName}} is a user-owned entity of the {{.Package}} module.
type {{.ModelName}} struct {
	ID        uint      ` + "`" + `json:"id"` + "`" + `
	UserID    uint      ` + "`" + `json:"user_id"` + "`" + `
	Name      string    ` + "`" + `json:"name"` + "`" + `
	CreatedAt time.Time ` + "`" + `json:"created_at"` + "`" + `
	UpdatedAt time.Time ` + "`" + `json:"updated_at"` + "`" + `
}

// {{.ModelName}}Repository persists {{.ModelName}}. Every method is confined to one user: a record
// of another user is reported as ErrNotFound, never read or changed.
type {{.ModelName}}Repository interface {
	Create(ctx context.Context, item *{{.ModelName}}) error
	Update(ctx context.Context, item *{{.ModelName}}) error
	Delete(ctx context.Context, userID, id uint) error
	FindByID(ctx context.Context, userID, id uint) (*{{.ModelName}}, error)
	FindAll(ctx context.Context, userID uint, page, pageSize int) ([]*{{.ModelName}}, int64, error)
}
`

const userScopedModelTemplate = `package {{.PackageName}}

import (
	"time"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

// {{.ModelName}}PO is the persistent object for {{.ModelName}}.
type {{.ModelName}}PO struct {
	ID        uint           ` + "`" + `gorm:"primaryKey"` + "`" + `
	UserID    uint           ` + "`" + `gorm:"not null;index"` + "`" + `
	Name      string         ` + "`" + `gorm:"size:255;not null"` + "`" + `
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt ` + "`" + `gorm:"index"` + "`" + `
}

func ({{.ModelName}}PO) TableName() string {
	return "{{.TableName}}"
}

func (po *{{.ModelName}}PO) toDomain() *domain.{{.ModelName}} {
	if po == nil {
		return nil
	}

	return &domain.{{.ModelName}}{
		ID:        po.ID,
		UserID:    po.UserID,
		Name:      po.Name,
		CreatedAt: po.CreatedAt,
		UpdatedAt: po.UpdatedAt,
	}
}

func new{{.ModelName}}PO(item *domain.{{.ModelName}}) *{{.ModelName}}PO {
	if item == nil {
		return nil
	}

	return &{{.ModelName}}PO{
		ID:        item.ID,
		UserID:    item.UserID,
		Name:      item.Name,
		CreatedAt: item.CreatedAt,
		UpdatedAt: item.UpdatedAt,
	}
}
`

const userScopedServiceTemplate = `package {{.PackageName}}

import (
	"context"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

// Service defines the business interface for {{.ModelName}}. Every method takes the ID of the
// signed-in user, who is the only one able to read or change the record.
type Service interface {
	Create(ctx context.Context, userID uint, req *Create{{.ModelName}}Request) (*domain.{{.ModelName}}, error)
	Update(ctx context.Context, userID, id uint, req *Update{{.ModelName}}Request) (*domain.{{.ModelName}}, error)
	Delete(ctx context.Context, userID, id uint) error
	GetByID(ctx context.Context, userID, id uint) (*domain.{{.ModelName}}, error)
	List(ctx context.Context, userID uint, page, pageSize int) ([]*domain.{{.ModelName}}, int64, error)
}

type service struct {
	repo domain.{{.ModelName}}Repository
}

var _ Service = (*service)(nil)

// NewService creates a new {{.Package}} service.
func NewService(repo domain.{{.ModelName}}Repository) *service {
	return &service{repo: repo}
}

// requireUser rejects a call that carries no signed-in user, so no query runs unowned.
func requireUser(userID uint) error {
	if userID == 0 {
		return domain.ErrAuthenticationRequired
	}
	return nil
}

func (s *service) Create(ctx context.Context, userID uint, req *Create{{.ModelName}}Request) (*domain.{{.ModelName}}, error) {
	if err := requireUser(userID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, domain.ErrInvalidInput
	}

	item := &domain.{{.ModelName}}{
		UserID: userID,
		Name:   name,
	}

	if err := s.repo.Create(ctx, item); err != nil {
		return nil, err
	}

	return item, nil
}

func (s *service) Update(ctx context.Context, userID, id uint, req *Update{{.ModelName}}Request) (*domain.{{.ModelName}}, error) {
	if err := requireUser(userID); err != nil {
		return nil, err
	}
	item, err := s.repo.FindByID(ctx, userID, id)
	if err != nil {
		return nil, err
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, domain.ErrInvalidInput
		}
		item.Name = name
	}

	if err := s.repo.Update(ctx, item); err != nil {
		return nil, err
	}

	return item, nil
}

func (s *service) Delete(ctx context.Context, userID, id uint) error {
	if err := requireUser(userID); err != nil {
		return err
	}
	return s.repo.Delete(ctx, userID, id)
}

func (s *service) GetByID(ctx context.Context, userID, id uint) (*domain.{{.ModelName}}, error) {
	if err := requireUser(userID); err != nil {
		return nil, err
	}
	return s.repo.FindByID(ctx, userID, id)
}

func (s *service) List(ctx context.Context, userID uint, page, pageSize int) ([]*domain.{{.ModelName}}, int64, error) {
	if err := requireUser(userID); err != nil {
		return nil, 0, err
	}
	return s.repo.FindAll(ctx, userID, page, pageSize)
}
`

const userScopedHandlerTemplate = `package {{.PackageName}}

import (
	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
	httphandler "github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/pagination"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Handler handles user-scoped HTTP requests for {{.ModelName}}. The owner is always the user that
// the auth middleware signed in (httphandler.GetUserID): never read a user ID from the path, the
// query, or the body.
type Handler struct {
	service Service
}

var (
	_ assembly.Module      = (*Handler)(nil)
	_ assembly.RouteModule = (*Handler)(nil)
	_ assembly.ErrorModule = (*Handler)(nil)
)

// NewHandler creates a new handler.
func NewHandler(service Service) *Handler {
	return &Handler{service: service}
}

// Name returns the starter name.
func (h *Handler) Name() string {
	return config.{{.StarterConst}}
}

func (h *Handler) List(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	req := pagination.FromContext(c)

	items, total, err := h.service.List(c.Request.Context(), userID, req.GetPage(), req.GetPerPage())
	if err != nil {
		response.HandleError(c, "Failed to list {{.RouteCollection}}", err)
		return
	}

	paginator := pagination.NewPaginator(to{{.ModelName}}Responses(items), total, req.GetPage(), req.GetPerPage())
	paginator.SetPath(c.Request.URL.Path)
	response.Success(c, paginator)
}

func (h *Handler) Get(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := httphandler.ParseID(c, "id")
	if !ok {
		return
	}

	item, err := h.service.GetByID(c.Request.Context(), userID, id)
	if err != nil {
		response.HandleError(c, "Failed to get {{.Package}}", err)
		return
	}

	response.Success(c, to{{.ModelName}}Response(item))
}

func (h *Handler) Create(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	var req Create{{.ModelName}}Request
	if !httphandler.BindJSON(c, &req) {
		return
	}

	item, err := h.service.Create(c.Request.Context(), userID, &req)
	if err != nil {
		response.HandleError(c, "Failed to create {{.Package}}", err)
		return
	}

	response.Created(c, to{{.ModelName}}Response(item))
}

func (h *Handler) Update(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := httphandler.ParseID(c, "id")
	if !ok {
		return
	}

	var req Update{{.ModelName}}Request
	if !httphandler.BindJSON(c, &req) {
		return
	}

	item, err := h.service.Update(c.Request.Context(), userID, id, &req)
	if err != nil {
		response.HandleError(c, "Failed to update {{.Package}}", err)
		return
	}

	response.Success(c, to{{.ModelName}}Response(item))
}

func (h *Handler) Delete(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := httphandler.ParseID(c, "id")
	if !ok {
		return
	}

	if err := h.service.Delete(c.Request.Context(), userID, id); err != nil {
		response.HandleError(c, "Failed to delete {{.Package}}", err)
		return
	}

	response.NoContent(c)
}
`

const userScopedRepositoryTemplate = `package {{.PackageName}}

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
)

type repository struct {
	db *gorm.DB
}

var _ domain.{{.ModelName}}Repository = (*repository)(nil)

// NewRepository creates a new repository.
func NewRepository(db *gorm.DB) *repository {
	return &repository{db: db}
}

// conn joins the caller's transaction when one is bound to ctx.
func (r *repository) conn(ctx context.Context) (*gorm.DB, error) {
	db := infradatabase.ResolveContextDB(ctx, r.db)
	if db == nil {
		return nil, domain.ErrServiceUnavailable
	}
	return db, nil
}

func (r *repository) Create(ctx context.Context, item *domain.{{.ModelName}}) error {
	if item.UserID == 0 {
		return domain.ErrAuthenticationRequired
	}
	db, err := r.conn(ctx)
	if err != nil {
		return err
	}
	po := new{{.ModelName}}PO(item)
	if err := db.Create(po).Error; err != nil {
		return err
	}

	item.ID = po.ID
	item.CreatedAt = po.CreatedAt
	item.UpdatedAt = po.UpdatedAt
	return nil
}

// Update changes one record of item.UserID. A record of another user is not found.
func (r *repository) Update(ctx context.Context, item *domain.{{.ModelName}}) error {
	db, err := r.conn(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	result := db.Model(&{{.ModelName}}PO{}).
		Where("user_id = ? AND id = ?", item.UserID, item.ID).
		Updates(map[string]any{"name": item.Name, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return domain.ErrNotFound
	}

	item.UpdatedAt = now
	return nil
}

func (r *repository) Delete(ctx context.Context, userID, id uint) error {
	db, err := r.conn(ctx)
	if err != nil {
		return err
	}
	result := db.Where("user_id = ? AND id = ?", userID, id).Delete(&{{.ModelName}}PO{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *repository) FindByID(ctx context.Context, userID, id uint) (*domain.{{.ModelName}}, error) {
	db, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	var po {{.ModelName}}PO
	if err := db.Where("user_id = ? AND id = ?", userID, id).Take(&po).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, domain.ErrNotFound
		}
		return nil, err
	}
	return po.toDomain(), nil
}

func (r *repository) FindAll(ctx context.Context, userID uint, page, pageSize int) ([]*domain.{{.ModelName}}, int64, error) {
	db, err := r.conn(ctx)
	if err != nil {
		return nil, 0, err
	}
	var (
		rows  []{{.ModelName}}PO
		total int64
	)

	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 15
	}

	owned := func() *gorm.DB {
		return db.Model(&{{.ModelName}}PO{}).Where("user_id = ?", userID)
	}
	if err := owned().Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := owned().Order("id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}

	items := make([]*domain.{{.ModelName}}, 0, len(rows))
	for i := range rows {
		items = append(items, rows[i].toDomain())
	}
	return items, total, nil
}
`

const userScopedRoutesTemplate = `package {{.PackageName}}

import "github.com/fastagi/fastbuild/api/internal/infra/router"

// RegisterRoutes registers HTTP routes for the {{.Package}} starter. Every route requires a signed-in
// user and reaches only that user's records; no route names a user in its path.
func (h *Handler) RegisterRoutes(r *router.Router) {
	r.Group("/{{.RouteCollection}}", func(group *router.Router) {
		group.WithMiddleware("auth")
		group.GET("", h.List).Name("{{.Package}}.index")
		group.POST("", h.Create).Name("{{.Package}}.store")
		group.GET("/:id", h.Get).Name("{{.Package}}.show").WhereNumber("id")
		group.PUT("/:id", h.Update).Name("{{.Package}}.update").WhereNumber("id")
		group.DELETE("/:id", h.Delete).Name("{{.Package}}.destroy").WhereNumber("id")
	})
}
`

const userScopedServiceTestTemplate = `package {{.PackageName}}

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

// memoryRepository confines every operation to one user, like the PostgreSQL repository.
type memoryRepository struct {
	items  map[uint]*domain.{{.ModelName}}
	nextID uint
}

var _ domain.{{.ModelName}}Repository = (*memoryRepository)(nil)

func newMemoryRepository() *memoryRepository {
	return &memoryRepository{items: map[uint]*domain.{{.ModelName}}{}}
}

func (m *memoryRepository) Create(_ context.Context, item *domain.{{.ModelName}}) error {
	m.nextID++
	item.ID = m.nextID
	stored := *item
	m.items[item.ID] = &stored
	return nil
}

func (m *memoryRepository) Update(_ context.Context, item *domain.{{.ModelName}}) error {
	stored, ok := m.items[item.ID]
	if !ok || stored.UserID != item.UserID {
		return domain.ErrNotFound
	}
	stored.Name = item.Name
	return nil
}

func (m *memoryRepository) Delete(_ context.Context, userID, id uint) error {
	stored, ok := m.items[id]
	if !ok || stored.UserID != userID {
		return domain.ErrNotFound
	}
	delete(m.items, id)
	return nil
}

func (m *memoryRepository) FindByID(_ context.Context, userID, id uint) (*domain.{{.ModelName}}, error) {
	stored, ok := m.items[id]
	if !ok || stored.UserID != userID {
		return nil, domain.ErrNotFound
	}
	found := *stored
	return &found, nil
}

func (m *memoryRepository) FindAll(_ context.Context, userID uint, _, _ int) ([]*domain.{{.ModelName}}, int64, error) {
	var items []*domain.{{.ModelName}}
	for _, stored := range m.items {
		if stored.UserID == userID {
			found := *stored
			items = append(items, &found)
		}
	}
	return items, int64(len(items)), nil
}

func Test{{.ServiceName}}HidesAnotherUsersRecords(t *testing.T) {
	svc := NewService(newMemoryRepository())
	ctx := context.Background()
	const owner, outsider uint = 1, 2

	created, err := svc.Create(ctx, owner, &Create{{.ModelName}}Request{Name: "Example"})
	require.NoError(t, err)
	assert.Equal(t, owner, created.UserID)

	_, err = svc.GetByID(ctx, outsider, created.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound)

	renamed := "Taken"
	_, err = svc.Update(ctx, outsider, created.ID, &Update{{.ModelName}}Request{Name: &renamed})
	assert.ErrorIs(t, err, domain.ErrNotFound)
	assert.ErrorIs(t, svc.Delete(ctx, outsider, created.ID), domain.ErrNotFound)

	items, total, err := svc.List(ctx, outsider, 1, 15)
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Zero(t, total)

	unchanged, err := svc.GetByID(ctx, owner, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "Example", unchanged.Name)
}

func Test{{.ServiceName}}LetsTheOwnerChangeAndDelete(t *testing.T) {
	svc := NewService(newMemoryRepository())
	ctx := context.Background()
	const owner uint = 1

	created, err := svc.Create(ctx, owner, &Create{{.ModelName}}Request{Name: "Example"})
	require.NoError(t, err)

	renamed := "Renamed"
	updated, err := svc.Update(ctx, owner, created.ID, &Update{{.ModelName}}Request{Name: &renamed})
	require.NoError(t, err)
	assert.Equal(t, "Renamed", updated.Name)

	require.NoError(t, svc.Delete(ctx, owner, created.ID))
	_, err = svc.GetByID(ctx, owner, created.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound)
}

func Test{{.ServiceName}}RequiresASignedInUser(t *testing.T) {
	svc := NewService(newMemoryRepository())
	ctx := context.Background()

	_, err := svc.Create(ctx, 0, &Create{{.ModelName}}Request{Name: "Unowned"})
	assert.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	_, err = svc.GetByID(ctx, 0, 1)
	assert.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	_, _, err = svc.List(ctx, 0, 1, 15)
	assert.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	assert.ErrorIs(t, svc.Delete(ctx, 0, 1), domain.ErrAuthenticationRequired)
}
`

const userScopedRepositoryTestTemplate = `package {{.PackageName}}

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// {{.PackageName}}Table mirrors the starter migration without the user foreign key, which would
// need the users table in this isolated schema.
const {{.PackageName}}Table = ` + "`" + `CREATE TABLE {{.TableName}} (
    id bigserial PRIMARY KEY,
    user_id bigint NOT NULL,
    name varchar(255) NOT NULL,
    created_at timestamptz,
    updated_at timestamptz,
    deleted_at timestamptz
)` + "`" + `

// TestRepositoryConfinesEveryQueryToOneUserPostgres runs when FASTBUILD_TEST_POSTGRES_DSN points at
// a disposable database. It proves the isolation in SQL, not in a test double.
func TestRepositoryConfinesEveryQueryToOneUserPostgres(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil)
	require.NoError(t, db.Exec({{.PackageName}}Table).Error)
	repo := NewRepository(db)
	ctx := context.Background()

	mine := &domain.{{.ModelName}}{UserID: 1, Name: "Mine"}
	theirs := &domain.{{.ModelName}}{UserID: 2, Name: "Theirs"}
	require.NoError(t, repo.Create(ctx, mine))
	require.NoError(t, repo.Create(ctx, theirs))
	assert.ErrorIs(t, repo.Create(ctx, &domain.{{.ModelName}}{Name: "Unowned"}), domain.ErrAuthenticationRequired)

	_, err := repo.FindByID(ctx, 2, mine.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound)
	assert.ErrorIs(t, repo.Update(ctx, &domain.{{.ModelName}}{ID: mine.ID, UserID: 2, Name: "Taken"}), domain.ErrNotFound)
	assert.ErrorIs(t, repo.Delete(ctx, 2, mine.ID), domain.ErrNotFound)

	found, err := repo.FindByID(ctx, 1, mine.ID)
	require.NoError(t, err)
	assert.Equal(t, "Mine", found.Name)

	items, total, err := repo.FindAll(ctx, 1, 1, 15)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, mine.ID, items[0].ID)

	mine.Name = "Renamed"
	require.NoError(t, repo.Update(ctx, mine))
	renamed, err := repo.FindByID(ctx, 1, mine.ID)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", renamed.Name)
	untouched, err := repo.FindByID(ctx, 2, theirs.ID)
	require.NoError(t, err)
	assert.Equal(t, "Theirs", untouched.Name)

	require.NoError(t, repo.Delete(ctx, 1, mine.ID))
	_, err = repo.FindByID(ctx, 1, mine.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound)
}
`

const userScopedMigrationTemplate = `package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("{{.MigrationID}}", &create{{.ModelName}}Table{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type create{{.ModelName}}Table struct {
	migration.BaseMigration
}

// Up creates the user-owned {{.TableName}} table as frozen SQL; later model changes need a new
// migration.
func (m *create{{.ModelName}}Table) Up(db *gorm.DB) error {
	return execStatements(db,
		` + "`" + `CREATE TABLE {{.TableName}} (
		    id bigserial NOT NULL,
		    user_id bigint NOT NULL,
		    name varchar(255) NOT NULL,
		    created_at timestamptz,
		    updated_at timestamptz,
		    deleted_at timestamptz,
		    CONSTRAINT {{.TableName}}_pkey PRIMARY KEY (id),
		    CONSTRAINT {{.TableName}}_user_fkey FOREIGN KEY (user_id)
		        REFERENCES users (id) ON DELETE CASCADE
		)` + "`" + `,
		` + "`" + `CREATE INDEX idx_{{.TableName}}_user_id ON {{.TableName}} (user_id, id)` + "`" + `,
		` + "`" + `CREATE INDEX idx_{{.TableName}}_deleted_at ON {{.TableName}} (deleted_at)` + "`" + `,
	)
}

// Down drops the {{.TableName}} table.
func (m *create{{.ModelName}}Table) Down(db *gorm.DB) error {
	return execStatements(db, ` + "`" + `DROP TABLE IF EXISTS {{.TableName}} CASCADE` + "`" + `)
}
`

// userScopedOpenAPIFragmentTemplate is the unscoped contract with the ownership stated: the routes,
// parameters, and responses are the same, and another user's record is an ordinary 404.
var userScopedOpenAPIFragmentTemplate = strings.Replace(openAPIFragmentTemplate,
	unownedFragmentDescription,
	"resources owned by the signed-in user; another user's record is reported as not found.", 1)

// userScopedModuleTemplates maps each unscoped module template to its user-scoped variant. The
// provider is unchanged: the starter depends only on the user starter, like the unscoped one.
var userScopedModuleTemplates = map[string]string{
	domainTemplate:      userScopedDomainTemplate,
	modelTemplate:       userScopedModelTemplate,
	serviceTemplate:     userScopedServiceTemplate,
	handlerTemplate:     userScopedHandlerTemplate,
	repositoryTemplate:  userScopedRepositoryTemplate,
	routesTemplate:      userScopedRoutesTemplate,
	serviceTestTemplate: userScopedServiceTestTemplate,
	migrationTemplate:   userScopedMigrationTemplate,
}
