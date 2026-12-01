-- 用量返还：管理员把用户在自然日时段内的余额计费消耗退回余额。
--
-- usage_refunds      一次返还操作（审计单）：时段、筛选条件、比例、金额、前后余额、操作人。
-- usage_refund_items 已返还的用量记录，以 usage_log_id 为主键保证每条消耗最多返还一次；
--                    认领用 INSERT ... ON CONFLICT DO NOTHING，并发返还不会重复退款。
-- usage_logs 是只追加表（可能已分区），这里不修改它。
CREATE TABLE IF NOT EXISTS usage_refunds (
    id               BIGSERIAL     PRIMARY KEY,
    user_id          BIGINT        NOT NULL,
    period_days      SMALLINT      NOT NULL,
    range_start      TIMESTAMPTZ   NOT NULL,
    range_end        TIMESTAMPTZ   NOT NULL,
    group_ids        BIGINT[]      NOT NULL DEFAULT '{}',
    models           TEXT[]        NOT NULL DEFAULT '{}',
    ratio_percent    SMALLINT      NOT NULL,
    request_count    INTEGER       NOT NULL DEFAULT 0,
    consumed_amount  DECIMAL(20,8) NOT NULL DEFAULT 0,
    refund_amount    DECIMAL(20,8) NOT NULL DEFAULT 0,
    balance_before   DECIMAL(20,8) NULL,
    balance_after    DECIMAL(20,8) NULL,
    redeem_code_id   BIGINT        NULL,
    operator_user_id BIGINT        NULL,
    notes            TEXT          NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    CONSTRAINT usage_refunds_period_days_check CHECK (period_days > 0),
    CONSTRAINT usage_refunds_ratio_percent_check CHECK (ratio_percent BETWEEN 1 AND 100),
    CONSTRAINT usage_refunds_range_check CHECK (range_start < range_end)
);

CREATE INDEX IF NOT EXISTS idx_usage_refunds_user_created
    ON usage_refunds (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS usage_refund_items (
    usage_log_id BIGINT        PRIMARY KEY,
    refund_id    BIGINT        NOT NULL REFERENCES usage_refunds(id) ON DELETE CASCADE,
    user_id      BIGINT        NOT NULL,
    actual_cost  DECIMAL(20,8) NOT NULL,
    created_at   TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_usage_refund_items_refund
    ON usage_refund_items (refund_id);
