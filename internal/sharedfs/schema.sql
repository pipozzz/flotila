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
  where v.node = flotila.me() and v.state = 'held'
$$;

-- Take a volume back that this node released cleanly.
create or replace function flotila.take(v text) returns boolean
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
begin
  update flotila.volumes set state = 'held', rev = rev + 1
  where name = v and node = flotila.me() and state = 'idle'
    and (want_node in ('', node) or want_at < now() - interval '70 seconds'); -- wantTTL
  return found;
end $$;

-- Ask for a volume; the control plane grants it. fresh: a mount of this
-- node died and has to be fenced, too.
create or replace function flotila.want(v text, r text, f boolean) returns void
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
begin
  update flotila.volumes set want_node = flotila.me(), want_req = r, want_fresh = f, want_at = now() where name = v;
  if not found then raise exception 'no shared volume %', v; end if;
end $$;

-- Give up a volume held as role r.
create or replace function flotila.release(v text, r text, clean boolean) returns boolean
language plpgsql security definer set search_path = pg_catalog, pg_temp as $$
begin
  update flotila.volumes set state = case when clean then 'idle' else 'dirty' end, rev = rev + 1
  where name = v and role = r and node = flotila.me() and state = 'held';
  return found;
end $$;

do $$ begin
  create role flotila_nodes nologin;
exception when duplicate_object or unique_violation then null; end $$;
revoke all on all functions in schema flotila from public;
grant usage on schema flotila to flotila_nodes;
grant execute on function flotila.me(), flotila.mine(), flotila.take(text),
  flotila.want(text, text, boolean), flotila.release(text, text, boolean) to flotila_nodes;
