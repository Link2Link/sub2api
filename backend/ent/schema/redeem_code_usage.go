package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// RedeemCodeUsage records the entitlement claimed by one user.
type RedeemCodeUsage struct{ ent.Schema }

func (RedeemCodeUsage) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("redeem_code_id"), field.Int64("user_id"),
		field.String("type"),
		field.Float("value").SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Int("validity_days"),
		field.Time("used_at").Default(time.Now).SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
	}
}

func (RedeemCodeUsage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("redeem_code", RedeemCode.Type).Ref("usages").Field("redeem_code_id").Unique().Required(),
		edge.From("user", User.Type).Ref("redeem_code_usages").Field("user_id").Unique().Required(),
	}
}

func (RedeemCodeUsage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("redeem_code_id", "user_id").Unique(),
		index.Fields("user_id", "used_at", "redeem_code_id"),
	}
}
