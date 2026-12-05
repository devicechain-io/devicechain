ALTER SEQUENCE "dashboard-management".audit_events_id_seq OWNED BY "dashboard-management".audit_events.id;
ALTER SEQUENCE "dashboard-management".dashboard_share_link_audits_id_seq OWNED BY "dashboard-management".dashboard_share_link_audits.id;
ALTER SEQUENCE "dashboard-management".dashboard_versions_id_seq OWNED BY "dashboard-management".dashboard_versions.id;
ALTER SEQUENCE "dashboard-management".dashboards_id_seq OWNED BY "dashboard-management".dashboards.id;
ALTER TABLE ONLY "dashboard-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"dashboard-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "dashboard-management".dashboard_management_migrations
 ADD CONSTRAINT dashboard_management_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboard_share_budgets
 ADD CONSTRAINT dashboard_share_budgets_pkey PRIMARY KEY (bucket);
ALTER TABLE ONLY "dashboard-management".dashboard_share_link_audits
 ADD CONSTRAINT dashboard_share_link_audits_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboard_share_link_audits ALTER COLUMN id SET DEFAULT nextval('"dashboard-management".dashboard_share_link_audits_id_seq'::regclass);
ALTER TABLE ONLY "dashboard-management".dashboard_share_links
 ADD CONSTRAINT dashboard_share_links_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboard_shares
 ADD CONSTRAINT dashboard_shares_dashboard_id_fkey FOREIGN KEY (dashboard_id) REFERENCES "dashboard-management".dashboards(id) ON DELETE CASCADE;
ALTER TABLE ONLY "dashboard-management".dashboard_shares
 ADD CONSTRAINT dashboard_shares_pkey PRIMARY KEY (tenant_id, dashboard_id, anchor_kind, anchor_token);
ALTER TABLE ONLY "dashboard-management".dashboard_versions
 ADD CONSTRAINT dashboard_versions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboard_versions ALTER COLUMN id SET DEFAULT nextval('"dashboard-management".dashboard_versions_id_seq'::regclass);
ALTER TABLE ONLY "dashboard-management".dashboards
 ADD CONSTRAINT dashboards_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboards ALTER COLUMN id SET DEFAULT nextval('"dashboard-management".dashboards_id_seq'::regclass);
ALTER TABLE ONLY "dashboard-management".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
BEGIN
 removed_tenant := OLD.tenant_id;
CREATE CONSTRAINT TRIGGER revoke_removed_customer_share_links AFTER DELETE ON "dashboard-management".dashboard_shares DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION "dashboard-management".revoke_removed_dashboard_shares();
CREATE FUNCTION "dashboard-management".revoke_removed_dashboard_shares() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 DECLARE
 removed_dashboard bigint;
CREATE INDEX "idx_dashboard-management_dashboard_versions_deleted_at" ON "dashboard-management".dashboard_versions USING btree (deleted_at);
CREATE INDEX "idx_dashboard-management_dashboard_versions_tenant_id" ON "dashboard-management".dashboard_versions USING btree (tenant_id);
CREATE INDEX "idx_dashboard-management_dashboards_deleted_at" ON "dashboard-management".dashboards USING btree (deleted_at);
CREATE INDEX "idx_dashboard-management_dashboards_tenant_id" ON "dashboard-management".dashboards USING btree (tenant_id);
CREATE INDEX "idx_dashboard-management_dashboards_token" ON "dashboard-management".dashboards USING btree (token);
CREATE INDEX idx_audit_tenant_time ON "dashboard-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_dashboard_share_link_audits_link_id ON "dashboard-management".dashboard_share_link_audits USING btree (link_id);
CREATE INDEX idx_dashboard_share_link_audits_tenant_id ON "dashboard-management".dashboard_share_link_audits USING btree (tenant_id);
CREATE INDEX idx_dashboard_share_links_dashboard_id ON "dashboard-management".dashboard_share_links USING btree (dashboard_id);
CREATE INDEX idx_dashboard_share_links_tenant_id ON "dashboard-management".dashboard_share_links USING btree (tenant_id);
CREATE INDEX idx_dashboard_shares_anchor ON "dashboard-management".dashboard_shares USING btree (tenant_id, anchor_kind, anchor_token);
CREATE SCHEMA "dashboard-management";
CREATE SEQUENCE "dashboard-management".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "dashboard-management".dashboard_share_link_audits_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "dashboard-management".dashboard_versions_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "dashboard-management".dashboards_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "dashboard-management".audit_events (
 id bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 tenant_id text,
 category text NOT NULL,
 actor text,
 table_name text,
 operation text NOT NULL,
 entity_pk text,
 entity_label text,
 rows_affected bigint,
 client_id text,
 session_id text,
 on_behalf_of text,
 proposal text
);
CREATE TABLE "dashboard-management".dashboard_management_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "dashboard-management".dashboard_share_budgets (
 bucket character varying(160) NOT NULL,
 window_minute bigint NOT NULL,
 spent bigint NOT NULL,
 admitted bigint NOT NULL,
 throttled bigint NOT NULL,
 allowed boolean NOT NULL
);
CREATE TABLE "dashboard-management".dashboard_share_link_audits (
 tenant_id character varying(128) NOT NULL,
 id bigint NOT NULL,
 link_id character varying(36) NOT NULL,
 dashboard_id bigint NOT NULL,
 customer_id character varying(32) NOT NULL,
 version_id bigint NOT NULL,
 actor character varying(256) NOT NULL,
 action character varying(16) NOT NULL,
 reason character varying(128) NOT NULL,
 created_at timestamp with time zone NOT NULL
);
CREATE TABLE "dashboard-management".dashboard_share_links (
 tenant_id character varying(128) NOT NULL,
 id character varying(36) NOT NULL,
 digest bytea NOT NULL,
 key_version bigint NOT NULL,
 dashboard_id bigint NOT NULL,
 version_id bigint NOT NULL,
 version integer NOT NULL,
 customer_id character varying(32) NOT NULL,
 customer_token character varying(128) NOT NULL,
 issuer_id bigint NOT NULL,
 issuer_generation bigint NOT NULL,
 payload jsonb NOT NULL,
 manifest jsonb NOT NULL,
 created_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 revoked_at timestamp with time zone
);
CREATE TABLE "dashboard-management".dashboard_shares (
 tenant_id character varying(128) NOT NULL,
 dashboard_id bigint NOT NULL,
 anchor_kind character varying(16) NOT NULL,
 anchor_token character varying(128) NOT NULL,
 created_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT dashboard_shares_anchor_kind_check CHECK (((anchor_kind)::text = ANY ((ARRAY['customer'::character varying, 'group'::character varying])::text[])))
);
CREATE TABLE "dashboard-management".dashboard_versions (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 dashboard_id bigint NOT NULL,
 version integer NOT NULL,
 label character varying(128),
 description character varying(1024),
 definition jsonb NOT NULL,
 published_by character varying(256)
);
CREATE TABLE "dashboard-management".dashboards (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128),
 description character varying(1024),
 definition jsonb NOT NULL,
 published_version integer
);
CREATE TABLE "dashboard-management".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TRIGGER revoke_dashboard_share_links AFTER DELETE ON "dashboard-management".dashboards FOR EACH ROW EXECUTE FUNCTION "dashboard-management".revoke_removed_dashboard_shares();
CREATE UNIQUE INDEX idx_dashboard_share_links_digest ON "dashboard-management".dashboard_share_links USING btree (digest);
CREATE UNIQUE INDEX uix_dashboard_versions_dashboard_version ON "dashboard-management".dashboard_versions USING btree (dashboard_id, version);
CREATE UNIQUE INDEX uix_dashboards_tenant_token ON "dashboard-management".dashboards USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
ELSE
 IF OLD.anchor_kind <> 'customer' THEN RETURN NULL; END IF;
ELSE
 reason_text := 'dashboard-deleted';
END $$;
END IF;
END IF;
IF EXISTS (
 SELECT 1 FROM "dashboard-management".dashboard_shares
 WHERE tenant_id = removed_tenant AND dashboard_id = removed_dashboard
 AND anchor_kind = 'customer' AND anchor_token = removed_customer
 ) THEN RETURN NULL; END IF;
IF EXISTS (SELECT 1 FROM "dashboard-management".dashboards
 WHERE tenant_id = removed_tenant AND id = removed_dashboard AND deleted_at IS NULL) THEN
 reason_text := 'customer-unshared';
IF TG_TABLE_NAME = 'dashboards' THEN
 removed_dashboard := OLD.id;
RETURN NULL;
WITH revoked AS (
 UPDATE "dashboard-management".dashboard_share_links SET revoked_at = revoked_time
 WHERE tenant_id = removed_tenant AND dashboard_id = removed_dashboard AND revoked_at IS NULL
 AND (removed_customer IS NULL OR customer_token = removed_customer)
 RETURNING tenant_id, id, dashboard_id, customer_id, version_id
 )
 INSERT INTO "dashboard-management".dashboard_share_link_audits
 (tenant_id, link_id, dashboard_id, customer_id, version_id, actor, action, reason, created_at)
 SELECT tenant_id, id, dashboard_id, customer_id, version_id, 'system', 'revoked', reason_text, revoked_time
 FROM revoked;
reason_text varchar(128);
removed_customer := OLD.anchor_token;
removed_customer varchar(128);
removed_dashboard := OLD.dashboard_id;
removed_tenant varchar(128);
revoked_time timestamptz := statement_timestamp();
