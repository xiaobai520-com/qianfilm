package auth

import (
	"context"
	"errors"
	"time"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"qianfilm/internal/apperr"
	"qianfilm/internal/bonnie"
	"qianfilm/internal/model"
)

// PhoneRegistrationProfile supplies the local password and nickname for a new account.
type PhoneRegistrationProfile struct {
	Password    string
	DisplayName string
}

// BonnieUser resolves a verified identity and applies registration details only when creating a local account.
func (s *Service) BonnieUser(ctx context.Context, identity bonnie.Identity, phone string, registration *PhoneRegistrationProfile) (*model.User, bool, error) {
	if !bonnie.ValidUserID(identity.ID) {
		return nil, false, apperr.New("Bonnie 返回的账号身份无效")
	}
	// 本地业务表（projects/jobs/media/orders 等）的归属字段都是 varchar(36)。
	// Bonnie 目前返回 36 位用户 ID；超长时直接报错，绝不截断成另一个 ID。
	if len(identity.ID) > 36 {
		return nil, false, apperr.New("Bonnie 用户 ID 超出本地业务字段长度")
	}
	phone, err := NormalizePhone(phone)
	if err != nil {
		return nil, false, err
	}
	var user model.User
	created := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bonnie_sub = ?", identity.ID).Take(&user).Error
		if err == nil {
			if user.Disabled {
				return apperr.Forbidden("该千影账号已停用")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		// 新账号的本地业务 ID 直接使用 Bonnie 用户 ID。若这个 ID 已被某条
		// 历史本地账号占用，不能悄悄把别人的业务数据接过来，直接报冲突。
		var collision model.User
		if err := tx.Where("id = ?", identity.ID).Take(&collision).Error; err == nil {
			return apperr.Conflict("Bonnie 用户 ID 与现有本地业务账号冲突")
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var existing model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("phone = ?", phone).Take(&existing).Error; err == nil {
			if existing.Disabled {
				return apperr.Forbidden("该千影账号已停用")
			}
			if existing.BonnieSub != nil {
				if *existing.BonnieSub == identity.ID {
					user = existing
					return nil
				}
				return apperr.Conflict("此手机号关联的千影账号已绑定其他 Bonnie 账号")
			}
			// Bonnie has verified this phone, so the local account with the same phone
			// is the same person. Link it without replacing the local profile or password.
			if err := tx.Model(&existing).Update("bonnie_sub", identity.ID).Error; duplicateIdentity(err) {
				return apperr.Conflict("该 Bonnie 账号已关联其他千影账号")
			} else if err != nil {
				return err
			}
			existing.BonnieSub = &identity.ID
			user = existing
			return s.invalidateAccount(ctx, user.ID)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		user, err = s.createBonnieUser(tx, identity, phone, registration)
		if err != nil {
			if duplicateIdentity(err) {
				return apperr.Conflict("该 Bonnie 账号已关联其他千影账号")
			}
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		if duplicateIdentity(err) {
			var existing model.User
			lookupErr := s.db.WithContext(ctx).Where("bonnie_sub = ?", identity.ID).Take(&existing).Error
			if lookupErr == nil && !existing.Disabled {
				return &existing, false, nil
			}
		}
		return nil, false, err
	}
	return &user, created, nil
}

// LocalAccountNeedsBonnieLink reports whether a phone belongs to a local account that is not linked yet.
func (s *Service) LocalAccountNeedsBonnieLink(phone string) (bool, error) {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return false, err
	}
	var user model.User
	err = s.db.Select("id", "bonnie_sub").Where("phone = ? AND disabled = ?", normalized, false).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return user.BonnieSub == nil, nil
}

// LinkBonnieUser 把已验证的 Bonnie 用户 ID 绑定到当前本地账号，并补齐缺失的手机号。
// 本地账号和业务数据都不改 ID，只写 users.bonnie_sub（必要时写 users.phone），并保证一对一。
func (s *Service) LinkBonnieUser(ctx context.Context, userID, subject, phone string) (*model.User, error) {
	return s.linkBonnieUser(ctx, userID, subject, phone, false)
}

func (s *Service) LinkWechatMiniBonnie(ctx context.Context, userID, subject, phone string) (*model.User, error) {
	return s.linkBonnieUser(ctx, userID, subject, phone, true)
}

func (s *Service) linkBonnieUser(ctx context.Context, userID, subject, phone string, requireSamePhone bool) (*model.User, error) {
	if userID == "" {
		return nil, apperr.Unauthorized("请先登录千影账号")
	}
	if !bonnie.ValidUserID(subject) {
		return nil, apperr.New("Bonnie 返回的账号身份无效")
	}
	if phone != "" {
		normalized, err := NormalizePhone(phone)
		if err != nil {
			return nil, err
		}
		phone = normalized
	}
	var user model.User
	err := s.UpdateAccount(ctx, userID, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND disabled = ?", userID, false).Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.Unauthorized("千影账号不存在或已停用")
			}
			return err
		}
		if phone != "" && (requireSamePhone || user.Phone != "") && user.Phone != phone {
			return apperr.Conflict("请使用该千影账号已绑定的手机号完成 Bonnie 验证")
		}
		if user.BonnieSub != nil {
			if *user.BonnieSub != subject {
				return apperr.Conflict("当前千影账号已关联其他 Bonnie 账号，请先解绑")
			}
		} else {
			var other model.User
			if err := tx.Where("bonnie_sub = ? AND id <> ?", subject, userID).Take(&other).Error; err == nil {
				return apperr.Conflict("该 Bonnie 账号已关联其他千影账号")
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := tx.Model(&user).Update("bonnie_sub", subject).Error; duplicateIdentity(err) {
				return apperr.Conflict("该 Bonnie 账号已关联其他千影账号")
			} else if err != nil {
				return err
			}
			user.BonnieSub = &subject
		}
		if phone != "" && user.Phone == "" {
			var taken int64
			if err := tx.Model(&model.User{}).Where("phone = ? AND id <> ?", phone, userID).Count(&taken).Error; err != nil {
				return err
			}
			if taken > 0 {
				return apperr.Conflict("该手机号已绑定其他千影账号")
			}
			if err := tx.Model(&user).Update("phone", phone).Error; duplicateIdentity(err) {
				return apperr.Conflict("该手机号已绑定其他千影账号")
			} else if err != nil {
				return err
			}
			user.Phone = phone
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// UnlinkBonnieUser 解绑前先确认没有待同步的积分消息，避免解绑后消息无法投递。
func (s *Service) UnlinkBonnieUser(ctx context.Context, userID string) (*model.User, error) {
	if userID == "" {
		return nil, apperr.Unauthorized("请先登录千影账号")
	}
	var user model.User
	err := s.UpdateAccount(ctx, userID, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND disabled = ?", userID, false).Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.Unauthorized("千影账号不存在或已停用")
			}
			return err
		}
		var pending int64
		if err := tx.Table("bonnie_point_outbox").
			Where("user_id = ? AND status IN ('pending','sending')", userID).Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return apperr.Conflict("还有积分同步消息未完成，请稍后再解绑")
		}
		if user.UsesBonnieWallet() {
			return apperr.Conflict("此账号正在使用 Bonnie 共享积分，无法解绑")
		}
		if user.BonnieSub == nil {
			return nil
		}
		if err := tx.Raw(`SELECT COUNT(*) FROM billing_orders o JOIN bonnie_recharges b
			ON b.order_id=CAST(o.id AS BINARY) WHERE o.user_id=? AND o.status='pending' AND o.expires_at>?`,
			userID, time.Now().UTC().Format("2006-01-02T15:04:05.000Z")).Scan(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return apperr.Conflict("还有待支付的 Bonnie 充值订单，请先处理订单再解绑")
		}
		if err := tx.Model(&user).Update("bonnie_sub", nil).Error; err != nil {
			return err
		}
		user.BonnieSub = nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (s *Service) createBonnieUser(tx *gorm.DB, identity bonnie.Identity, phone string, registration *PhoneRegistrationProfile) (model.User, error) {
	if err := s.canCreateIdentityUser(tx); err != nil {
		return model.User{}, err
	}
	displayName := phoneRegistrationName(phone, identity.DisplayName)
	salt, passwordHash := randomHex(16), randomHex(64)
	if registration != nil {
		displayName = phoneRegistrationName(phone, registration.DisplayName)
		if registration.Password != "" {
			passwordHash = hashPassword(registration.Password, salt)
		}
	}
	user := model.User{
		ID: identity.ID, Username: "bonnie_" + identity.ID, DisplayName: displayName,
		Phone: phone, Salt: salt, PasswordHash: passwordHash, BonnieSub: &identity.ID, BonnieWallet: true,
	}
	err := tx.Create(&user).Error
	return user, err
}

func (s *Service) canCreateIdentityUser(db *gorm.DB) error {
	// REGISTRATION_ENABLED 只控制本地自助注册；Bonnie 用户已经由 Bonnie
	// 完成身份验证，首次登录必须能自动落一条本地业务账号，不能再被本地
	// 注册开关拦住。账号总数上限仍然保留，避免异常调用无限建号。
	var count int64
	if err := db.Model(&model.User{}).Where("disabled = ?", false).Count(&count).Error; err != nil {
		return err
	}
	if count >= int64(s.maxAccounts) {
		return apperr.Forbidden("站点账号数已达上限")
	}
	return nil
}

func duplicateIdentity(err error) bool {
	var mysqlError *mysql.MySQLError
	return errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &mysqlError) && mysqlError.Number == 1062)
}
