ALTER SEQUENCE "dashboard-management".audit_events_id_seq OWNED BY "dashboard-management".audit_events.id;
ALTER SEQUENCE "dashboard-management".dashboard_share_link_audits_id_seq OWNED BY "dashboard-management".dashboard_share_link_audits.id;
ALTER SEQUENCE "dashboard-management".dashboard_versions_id_seq OWNED BY "dashboard-management".dashboard_versions.id;
ALTER SEQUENCE "dashboard-management".dashboards_id_seq OWNED BY "dashboard-management".dashboards.id;
ALTER TABLE ONLY "dashboard-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"dashboard-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "dashboard-management".dashboard_management_migrations
 ADD CONSTRAINT dashboard_management_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "dashboard-management".dashboard_notes
 ADD CONSTRAINT dashboard_notes_dashboard_id_fkey FOREIGN KEY (dashboard_id) REFERENCES "dashboard-management".dashboards(id) ON DELETE CASCADE;
ALTER TABLE ONLY "dashboard-management".dashboard_notes
 ADD CONSTRAINT dashboard_notes_pkey PRIMARY KEY (id);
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
CREATE INDEX "idx_dashboard-management_dashboard_versions_deleted_at" ON "dashboard-management".dashboard_versions USING btree (deleted_at);
CREATE INDEX "idx_dashboard-management_dashboard_versions_tenant_id" ON "dashboard-management".dashboard_versions USING btree (tenant_id);
CREATE INDEX "idx_dashboard-management_dashboards_deleted_at" ON "dashboard-management".dashboards USING btree (deleted_at);
CREATE INDEX "idx_dashboard-management_dashboards_tenant_id" ON "dashboard-management".dashboards USING btree (tenant_id);
CREATE INDEX "idx_dashboard-management_dashboards_token" ON "dashboard-management".dashboards USING btree (token);
CREATE INDEX idx_audit_tenant_time ON "dashboard-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_dashboard_notes_dashboard ON "dashboard-management".dashboard_notes USING btree (dashboard_id, starts_at DESC);
CREATE INDEX idx_dashboard_share_link_audits_link ON "dashboard-management".dashboard_share_link_audits USING btree (tenant_id, link_id);
CREATE INDEX idx_dashboard_share_links_dashboard ON "dashboard-management".dashboard_share_links USING btree (tenant_id, dashboard_id, created_at DESC);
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
CREATE TABLE "dashboard-management".dashboard_notes (
 tenant_id character varying(128) NOT NULL,
 id character varying(36) NOT NULL,
 dashboard_id bigint NOT NULL,
 device_token character varying(128),
 device_id bigint,
 starts_at timestamp with time zone NOT NULL,
 ends_at timestamp with time zone,
 body character varying(500) NOT NULL,
 author character varying(256) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_dashboard_notes_device CHECK (((device_token IS NULL) = (device_id IS NULL))),
 CONSTRAINT ck_dashboard_notes_range CHECK (((ends_at IS NULL) OR (ends_at > starts_at)))
);
CREATE TABLE "dashboard-management".dashboard_share_budgets (
 bucket character varying(160) NOT NULL,
 window_minute bigint NOT NULL,
 spent integer NOT NULL,
 admitted bigint DEFAULT 0 NOT NULL,
 throttled bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "dashboard-management".dashboard_share_link_audits (
 tenant_id character varying(128) NOT NULL,
 id bigint NOT NULL,
 link_id character varying(36) NOT NULL,
 dashboard_id bigint NOT NULL,
 customer_token character varying(128) NOT NULL,
 version integer NOT NULL,
 actor character varying(256) NOT NULL,
 action character varying(16) NOT NULL,
 reason character varying(32) NOT NULL,
 created_at timestamp with time zone DEFAULT now() NOT NULL
);
CREATE TABLE "dashboard-management".dashboard_share_links (
 tenant_id character varying(128) NOT NULL,
 id character varying(36) NOT NULL,
 digest bytea NOT NULL,
 key_id character varying(16) NOT NULL,
 dashboard_id bigint NOT NULL,
 dashboard_token character varying(128) NOT NULL,
 version_id bigint NOT NULL,
 version integer NOT NULL,
 share_since timestamp with time zone NOT NULL,
 customer_id bigint NOT NULL,
 customer_token character varying(128) NOT NULL,
 issuer character varying(256) NOT NULL,
 issuer_grant character varying(64) NOT NULL,
 payload jsonb NOT NULL,
 manifest jsonb NOT NULL,
 created_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 revoked_at timestamp with time zone,
 revoked_reason character varying(32)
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
CREATE UNIQUE INDEX uix_dashboard_versions_dashboard_version ON "dashboard-management".dashboard_versions USING btree (dashboard_id, version);
CREATE UNIQUE INDEX uix_dashboards_tenant_token ON "dashboard-management".dashboards USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uq_dashboard_share_links_digest ON "dashboard-management".dashboard_share_links USING btree (digest);
