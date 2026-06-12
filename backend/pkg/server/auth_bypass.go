package router

import (
	"fmt"
	"slices"
	"time"

	"pentagi/pkg/server/models"
	"pentagi/pkg/server/rdb"

	"github.com/gin-gonic/gin"
	"github.com/jinzhu/gorm"
)

type authBypassIdentity struct {
	ExpiresAt  int64
	Privileges []string
	RoleID     uint64
	Type       string
	UserHash   string
	UserID     uint64
	UserName   string
	UUID       string
}

func newAuthBypassMiddleware(db *gorm.DB) (gin.HandlerFunc, error) {
	var user models.User
	if err := db.
		Where("status = ?", models.UserStatusActive).
		Order("id ASC").
		Take(&user).Error; err != nil {
		return nil, fmt.Errorf("load bootstrap user for auth bypass: %w", err)
	}

	var privileges []string
	if err := db.
		Table("privileges").
		Where("role_id = ?", user.RoleID).
		Order("name ASC").
		Pluck("name", &privileges).Error; err != nil {
		return nil, fmt.Errorf("load bootstrap privileges for auth bypass: %w", err)
	}

	uuid, err := rdb.MakeUuidStrFromHash(user.Hash)
	if err != nil {
		uuid = ""
	}

	identity := authBypassIdentity{
		ExpiresAt:  time.Now().Add(10 * 365 * 24 * time.Hour).Unix(),
		Privileges: ensureAuthBypassPrivileges(privileges),
		RoleID:     user.RoleID,
		Type:       user.Type.String(),
		UserHash:   user.Hash,
		UserID:     user.ID,
		UserName:   user.Name,
		UUID:       uuid,
	}

	return func(c *gin.Context) {
		now := time.Now().Unix()

		c.Set("prm", identity.Privileges)
		c.Set("uid", identity.UserID)
		c.Set("uhash", identity.UserHash)
		c.Set("rid", identity.RoleID)
		c.Set("exp", identity.ExpiresAt)
		c.Set("gtm", now)
		c.Set("tid", identity.Type)
		c.Set("uname", identity.UserName)
		c.Set("uuid", identity.UUID)
		c.Next()
	}, nil
}

func ensureAuthBypassPrivileges(privileges []string) []string {
	required := []string{
		"providers.view",
		"flows.view",
		"flows.create",
		"flows.edit",
		"assistants.view",
		"assistants.create",
		"settings.view",
	}

	result := append([]string{}, privileges...)
	for _, privilege := range required {
		if !slices.Contains(result, privilege) {
			result = append(result, privilege)
		}
	}

	return result
}
