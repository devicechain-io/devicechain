ALTER SEQUENCE automation.audit_events_id_seq OWNED BY automation.audit_events.id;
ALTER TABLE ONLY automation.audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.audit_events ALTER COLUMN id SET DEFAULT nextval('automation.audit_events_id_seq'::regclass);
ALTER TABLE ONLY automation.automation_migrations
 ADD CONSTRAINT automation_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
CREATE INDEX idx_audit_tenant_time ON automation.audit_events USING btree (tenant_id, occurred_time DESC);
CREATE SCHEMA automation;
CREATE SEQUENCE automation.audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE automation.audit_events (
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
CREATE TABLE automation.automation_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE automation.purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
