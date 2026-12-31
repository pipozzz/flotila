-- Who holds which shared volume. Changed by the control plane (the owner)
-- and, for its own volumes only, by a node through the functions below:
-- a node's role has no rights on the tables. A change here needs a higher
-- schemaVersion (store.go) and must work on a database that has the old one.
--
--   free -> held -> idle (unmounted cleanly: the same node may take it back)
--                -> dirty (the mount died: locks may remain, fence first)
--        -> fencing -> held (by a new role)
create schema if not exists flotila;
revoke all on schema flotila from public;

create table if not exists flotila.settings (
  one boolean primary key default true check (one),
  version int not null,
  bucket text not null,
  access_key text not null,
  secret_key text not null
);
create table if not exists flotila.nodes (
  role name primary key,
  node text not null unique
);
create table if not exists flotila.volumes (
  name text primary key check (name ~ '^[a-z0-9][a-z0-9-]{0,39}$'),
  passphrase text not null,
  pem text not null,
  state text not null default 'free' check (state in ('free', 'held', 'idle', 'dirty', 'fencing')),
  node text not null default '',
  role text not null default '',
  pass text not null default '',
  req text not null default '',
  rev bigint not null default 0,
  want_node text not null default '',
  want_req text not null default '',
  want_fresh boolean not null default false,
  want_at timestamptz
);
-- Version 2: what the volume is for (the control plane's name of it, unique
-- while the volume is not deleted), the password of its reader (name.ro) and
-- when it was deleted (its data goes after that).
alter table flotila.volumes add column if not exists label text not null default '';
alter table flotila.volumes add column if not exists ro_pass text not null default '';
alter table flotila.volumes add column if not exists deleted_at timestamptz;
create unique index if not exists volumes_label on flotila.volumes (label) where label <> '' and deleted_at is null;
-- Version 3: volumes several nodes may hold at once (Store.Several). Once many
-- is set, holders has a row per node that holds the volume, with the states
-- above, and state, node, role, pass and req here stay empty. wants: every
-- node that asks, for all volumes; want_* here only keeps the last one.
alter table flotila.volumes add column if not exists many boolean not null default false;
create table if not exists flotila.holders (
  volume text not null references flotila.volumes (name) on delete cascade,
  node text not null,
  state text not null check (state in ('held', 'idle', 'dirty', 'fencing')),
  role text not null unique,
  pass text not null,
  req text not null,
  primary key (volume, node)
);
create table if not exists flotila.wants (
  volume text not null references flotila.volumes (name) on delete cascade,
  node text not null,
  req text not null,
  fresh boolean not null,
  at timestamptz not null default now(),
  primary key (volume, node)
);

-- The node that is signed in.
create or replace function flotila.me() returns text
language plpgsql stable security definer set search_path = pg_catalog, pg_temp as $$
declare n text;
begin
  select node into n from flotila.nodes where role = session_user;
  if n is null then raise exception 'not a storage node: %', session_user; end if;
  return n;
end $$;

-- What the node holds, with everything a mount needs.
create or replace function flotila.mine(
  out name text, out role text, out pass text, out req text, out passphrase text, out pem text,
  out bucket text, out access_key text, out secret_key text) returns setof record
language sql stable security definer set search_path = pg_catalog, pg_temp as $$
  select v.name, v.role, v.pass, v.req, v.passphrase, v.pem, s.bucket, s.access_key, s.secret_key
  from flotila.volumes v cross join flotila.settings s
  where v.node = flotila.me() and v.state = 'held' and v.deleted_at is null
  union all
  select v.name, h.role, h.pass, h.req, v.passphrase, v.pem, s.bucket, s.access_key, s.secret_key
  from flotila.holders h join flotila.volumes v on v.name = h.volume cross join flotila.settings s
  where h.node = flotila.me() and h.state = 'held' and v.deleted_at is null
$$;

-- Take a volume back that this node released cleanly. When others hold it, too,
-- or wait for it, the control plane decides (want).
create or replace function flotila.take(v text) returns boolean
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
declare n text := flotila.me(); m boolean;
begin
  select many into m from flotila.volumes where name = v and deleted_at is null for update;
  if m then
    update flotila.holders h set state = 'held' where h.volume = v and h.node = n and h.state = 'idle'
      and not exists (select from flotila.holders o where o.volume = v and o.node <> n and o.state <> 'idle')
      and not exists (select from flotila.wants w where w.volume = v and w.node <> n and w.at > now() - interval '70 seconds'); -- wantTTL
    return found;
  end if;
  update flotila.volumes set state = 'held', rev = rev + 1
  where name = v and node = flotila.me() and state = 'idle' and deleted_at is null
    and (want_node in ('', node) or want_at < now() - interval '70 seconds'); -- wantTTL
  return found;
end $$;

-- Ask for a volume; the control plane grants it. fresh: a mount of this
-- node died and has to be fenced, too.
create or replace function flotila.want(v text, r text, f boolean) returns void
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
declare n text := flotila.me(); m boolean;
begin
  select many into m from flotila.volumes where name = v and deleted_at is null for update;
  if not found then raise exception 'no shared volume %', v; end if;
  insert into flotila.wants as w (volume, node, req, fresh) values (v, n, r, f)
    on conflict (volume, node) do update set req = excluded.req, fresh = excluded.fresh, at = now();
  if not m then
    update flotila.volumes set want_node = n, want_req = r, want_fresh = f, want_at = now() where name = v;
  end if;
end $$;

-- Read a volume wherever it is mounted (a backup): with a role that cannot
-- write. It is made at the first call; the grants cover the tables made since.
create or replace function flotila.read(v text,
  out name text, out role text, out pass text, out req text, out passphrase text, out pem text,
  out bucket text, out access_key text, out secret_key text) returns setof record
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
declare p text; ro text := v || '.ro';
begin
  perform flotila.me();
  perform pg_advisory_xact_lock(7261002, hashtext(v));
  select x.ro_pass into p from flotila.volumes x where x.name = v and x.deleted_at is null;
  if not found then raise exception 'no shared volume %', v; end if;
  if p = '' then
    p := replace(gen_random_uuid()::text || gen_random_uuid()::text, '-', '');
    execute format('create role %I login password %L', ro, p);
    update flotila.volumes x set ro_pass = p where x.name = v;
  end if;
  execute format('grant usage on schema %I to %I', v, ro);
  execute format('grant select on all tables in schema %I to %I', v, ro);
  return query select x.name, ro, p, ''::text, x.passphrase, x.pem, s.bucket, s.access_key, s.secret_key
    from flotila.volumes x cross join flotila.settings s where x.name = v;
end $$;

-- Give up a volume held as role r.
create or replace function flotila.release(v text, r text, clean boolean) returns boolean
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
begin
  update flotila.volumes set state = case when clean then 'idle' else 'dirty' end, rev = rev + 1
  where name = v and role = r and node = flotila.me() and state = 'held';
  if found then return true; end if;
  update flotila.holders set state = case when clean then 'idle' else 'dirty' end
  where volume = v and role = r and node = flotila.me() and state = 'held';
  return found;
end $$;

do $$ begin
  create role flotila_nodes nologin;
exception when duplicate_object or unique_violation then null; end $$;
revoke all on all functions in schema flotila from public;
grant usage on schema flotila to flotila_nodes;
grant execute on function flotila.me(), flotila.mine(), flotila.take(text), flotila.read(text),
  flotila.want(text, text, boolean), flotila.release(text, text, boolean) to flotila_nodes;
