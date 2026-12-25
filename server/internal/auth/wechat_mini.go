package auth

import (
	"context"
	"errors"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

// ResolveWechatMiniAccount reserves a stable local ID for the verified number
// before delegating to Bonnie. Local registration and the OpenID mapping commit
// together, so retries never have to invent a new product_user_id.
func (s *Service) ResolveWechatMiniAccount(ctx context.Context, appID, openID, phone string) (*model.User, error) {
	for attempt := 0; ; attempt++ {
		user, err := s.resolveWechatMiniAccount(ctx, appID, openID, phone)
		var dbError *mysql.MySQLError
		if attempt == 0 && (duplicateIdentity(err) || (errors.As(err, &dbError) && dbError.Number == 1213)) {
			continue
		}
		if duplicateIdentity(err) {
			return nil, apperr.Conflict("该微信或千影账号已有其他微信关联")
		}
		return user, err
	}
}

func (s *Service) resolveWechatMiniAccount(ctx context.Context, appID, openID, phone string) (*model.User, error) {
	var user model.User
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var users []model.User
		if err := tx.Clauses(lock).Where("phone = ?", phone).Limit(2).Find(&users).Error; err != nil {
			return err
		}
		if len(users) > 1 {
			return apperr.Conflict("该手机号关联多个千影账号，请联系管理员核对")
		}
		if len(users) == 1 {
			user = users[0]
			if user.Disabled {
				return apperr.Forbidden("该千影账号已停用")
			}
		}
		var identities []model.WechatMiniIdentity
		if err := tx.Clauses(lock).Where("app_id = ? AND (open_id = ? OR user_id = ?)", appID, openID, user.ID).Find(&identities).Error; err != nil {
			return err
		}
		for _, identity := range identities {
			if identity.OpenID != openID || identity.UserID != user.ID {
				return apperr.Conflict("该微信或手机号已关联其他千影账号，请使用原账号登录")
			}
		}
		if user.ID == "" {
			if err := s.canCreateIdentityUser(tx); err != nil {
				return err
			}
			id := randomHex(16)
			user = model.User{ID: id, Username: "wechat_" + id, DisplayName: phoneRegistrationName(phone, ""), Phone: phone,
				Salt: randomHex(16), PasswordHash: randomHex(64), WechatOpenID: appID + ":" + openID}
			if err := tx.Create(&user).Error; err != nil {
				return err
			}
		} else if user.WechatOpenID == "" {
			user.WechatOpenID = appID + ":" + openID
			if err := tx.Model(&user).Update("wechat_open_id", user.WechatOpenID).Error; err != nil {
				return err
			}
			if err := s.invalidateAccount(ctx, user.ID); err != nil {
				return err
			}
		}
		if len(identities) == 0 {
			return tx.Create(&model.WechatMiniIdentity{AppID: appID, OpenID: openID, UserID: user.ID}).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}
