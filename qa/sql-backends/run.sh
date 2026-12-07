#!/usr/bin/env bash
# Black-box QA of the SQL persistence layer, on SQLite and on PostgreSQL. See qa-runbook.md.
#
#   ./run.sh                       both engines, all cases
#   ./run.sh --engine sqlite       one engine (sqlite | postgres | both)
#   ./run.sh B3 E1                 only these cases
#   ./run.sh --list                list case ids
#   SKIP="H1 H2 H3" ./run.sh       leave cases out        (QA_NO_VM=1 skips every Parallels case)
#   QA_BIN=/path/prldevops ./run.sh    use a prebuilt binary instead of building ./src
#   QA_KEEP=1 ./run.sh             keep the databases and logs for inspection
#
# Needs: curl jq openssl sqlite3; for postgres: psql, pg_dump and the dev compose postgres (make dev-local-up);
# for part H: Parallels Desktop + prlctl on this mac. Exit: 0 no FAIL, 1 any FAIL or engine parity gap, 2 setup failed.

QA_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
source "$QA_DIR/lib.sh"

ALL="A1 A2 B1 B2 B3 B4 B5 B6 B7 C1 C2 C3 D1 D2 D3 E1 E2 E4 F1 F2 I1 I2 I3 K1 K2 G1 G2 G3 H1 H2 H3 E3 E5 E6 E7 J1 M1 S1 Z1 U1"

is2xx() { [ "$1" -ge 200 ] 2>/dev/null && [ "$1" -lt 300 ]; }
is4xx() { [ "$1" -ge 400 ] 2>/dev/null && [ "$1" -lt 500 ]; }
jpost() { req POST "$ORCH$1" "${3:-$TOK}" "$2"; }   # jpost <path> <json> [token]

mk_user() { # mk_user <username> <password> -> user id (on stdout)
  local c; c=$(jpost /v1/auth/users "$(jq -nc --arg u "$1" --arg p "$2" '{username:$u,name:$u,email:($u+"@qa.example.com"),password:$p}')")
  is2xx "$c" || { log "    mk_user $1 -> HTTP $c: $(head -c 200 "$QA_LAST")"; return 1; }
  jq -r '.id // empty' "$QA_LAST"
}
rm_user() { req DELETE "$ORCH/v1/auth/users/$1" "$TOK" >/dev/null; }
mk_key() { # mk_key <name> <key> <secret> [expires_at] -> key id
  local c; c=$(jpost /v1/auth/api_keys "$(jq -nc --arg n "$1" --arg k "$2" --arg s "$3" --arg e "${4:-}" \
    '{name:$n,key:$k,secret:$s} + (if $e=="" then {} else {expires_at:$e} end)')")
  is2xx "$c" || { log "    mk_key $1 -> HTTP $c: $(head -c 200 "$QA_LAST")"; return 1; }
  jq -r '.id // empty' "$QA_LAST"
}
mk_cm() { # mk_cm <name> <pw|key> <secret> -> catalog manager id. The service calls the URL before storing, so it points at the stub.
  local body c
  if [ "$2" = pw ]; then
    body=$(jq -nc --arg n "$1" --arg u "$QA_STUB_URL" --arg cu "$CAN_CM_USER" --arg p "$3" \
      '{name:$n,url:$u,authentication_method:"credentials",username:$cu,password:$p,active:true,global:false}')
  else
    body=$(jq -nc --arg n "$1" --arg u "$QA_STUB_URL" --arg k "$3" \
      '{name:$n,url:$u,authentication_method:"api_key",api_key:$k,active:true,global:false}')
  fi
  c=$(jpost /v1/catalog-managers "$body")
  is2xx "$c" || { log "    mk_cm $1 -> HTTP $c: $(head -c 200 "$QA_LAST")"; return 1; }
  jq -r '.id // empty' "$QA_LAST"
}
# cm_revalidate <id> <pw|key>: a PUT with no credentials makes the service call the manager with the STORED ones
cm_revalidate() {
  local body
  if [ "$2" = pw ]; then body=$(jq -nc --arg n "qa-reval" --arg u "$QA_STUB_URL" --arg cu "$CAN_CM_USER" '{name:$n,url:$u,authentication_method:"credentials",username:$cu,active:true,global:false}')
  else body=$(jq -nc --arg n "qa-reval" --arg u "$QA_STUB_URL" '{name:$n,url:$u,authentication_method:"api_key",active:true,global:false}'); fi
  req PUT "$ORCH/v1/catalog-managers/$1" "$TOK" "$body"
}
claim_id() { oget /v1/auth/claims | jq -r --arg n "$1" '[.[]|select(.name==$n)][0].id // empty'; }

# ================================================================ Part A - boot and schema

case_A1() {
  case_begin A1 "both nodes boot clean on $ENGINE and report healthy"
  ck "orchestrator probe answers" 'curl -fsS -m 5 "$ORCH/health/probe" >/dev/null'
  ck "host probe answers"         'curl -fsS -m 5 "$HOST/health/probe" >/dev/null'
  ck "no panic in either log"     '! grep -qiE "panic:|fatal error" "$QA_TMP/$ENGINE-orch.log" "$QA_TMP/$ENGINE-host.log"'
  warn "orchestrator log names the $ENGINE engine" 'grep -qi "$ENGINE" "$QA_TMP/$ENGINE-orch.log"'
  case_end
}

case_A2() {
  case_begin A2 "the expected tables exist on both nodes"
  local t missing=""
  for t in users roles claims role_claims user_roles user_claims api_keys catalog_managers catalog_manifests jobs \
           packer_templates user_configs reverse_proxies reverse_proxy_hosts orchestrator_enrollment_tokens \
           configurations orchestrator_hosts vm_snapshots virtual_machines setting_definitions setting_values \
           setting_sync_states node_settings setting_meta resource_reservations placement_guards job_links schema_metadata; do
    db_tables orch | grep -qx "$t" || missing="$missing $t"
  done
  ck "orchestrator database has every table (missing:${missing:- none})" '[ -z "$missing" ]'
  ck "host database has the users and jobs tables" 'db_tables host | grep -qx users && db_tables host | grep -qx jobs'
  if [ "$ENGINE" = sqlite ]; then
    ck "vm_snapshots is keyed on (host_id, vm_id, id)" '[ "$(dbq orch "select count(*) from pragma_table_info('"'vm_snapshots'"') where pk>0")" = 3 ]'
  else
    ck "vm_snapshots is keyed on (host_id, vm_id, id)" '[ "$(dbq orch "select count(*) from information_schema.key_column_usage k join information_schema.table_constraints t on k.constraint_name=t.constraint_name and k.table_schema=t.table_schema where t.constraint_type='"'PRIMARY KEY'"' and t.table_name='"'vm_snapshots'"' and t.table_schema=current_schema()")" = 3 ]'
  fi
  warn "schema_metadata holds a version row (a fresh install may record none until a migration runs)" '[ "$(db_count orch schema_metadata)" -ge 1 ]'
  ck "root user was seeded" '[ "$(db_count orch users "username='"'"'root'"'"'")" = 1 ]'
  case_end
}

# ================================================================ Part B - authentication and users

case_B1() {
  case_begin B1 "login: right password, wrong password, missing fields, token validation"
  local t c
  t=$(tok "$ORCH" root "$ROOT_PW")
  ck "root logs in" '[ -n "$t" ]'
  c=$(tok_code "$ORCH" root "wrong-$(rand 6)"); note "wrong password -> HTTP $c"
  ck "wrong password is refused with a 4xx and never a token (got $c)" 'is4xx "$c"'
  c=$(tok_code "$ORCH" "nobody-$(rand 6)" x); note "unknown user -> HTTP $c"
  ck "unknown user is refused with a 4xx (got $c)" 'is4xx "$c"'
  ck "empty credentials are refused with a 4xx" 'is4xx "$(tok_code "$ORCH" "" "")"'
  ck "request without a token is 401" '[ "$(curl -s -o /dev/null -w "%{http_code}" "$ORCH/v1/auth/users")" = 401 ]'
  ck "request with a garbage token is 401" '[ "$(req GET "$ORCH/v1/auth/users" "not.a.token")" = 401 ]'
  ck "token validates" 'is2xx "$(req POST "$ORCH/v1/auth/token/validate" "$t" "$(jq -nc --arg t "$t" "{token:\$t}")")"'
  case_end
}

case_B2() {
  case_begin B2 "root password is stored as a bcrypt hash, never in clear"
  local h; h=$(dbq orch "select password from users where username='root'")
  ck "stored value is a bcrypt hash" 'echo "$h" | grep -qE "^\\\$2[aby]\\\$"'
  ck "stored value is not the root password" '[ "$h" != "$ROOT_PW" ]'
  case_end
}

case_B3() {
  case_begin B3 "user create, login, no secret leaks through the API"
  local u="qa-b3-$(rand 6)" id h
  id=$(mk_user "$u" "$CAN_USER_PW")
  ck "user created with an id" '[ -n "$id" ]'
  ck "new user can log in" '[ -n "$(tok "$ORCH" "$u" "$CAN_USER_PW")" ]'
  ck "wrong password refused" 'is4xx "$(tok_code "$ORCH" "$u" "$CAN_USER_PW-x")"'
  h=$(dbq orch "select password from users where username='$u'")
  ck "stored password is a bcrypt hash" 'echo "$h" | grep -qE "^\\\$2[aby]\\\$"'
  req GET "$ORCH/v1/auth/users/$id" "$TOK" >/dev/null
  ck "GET user does not return the password or its hash" '! grep -qF -e "$CAN_USER_PW" -e "$h" "$QA_LAST"'
  req GET "$ORCH/v1/auth/users" "$TOK" >/dev/null
  ck "list users does not return the password or its hash" '! grep -qF -e "$CAN_USER_PW" -e "$h" "$QA_LAST"'
  rm_user "$id"
  case_end
}

case_B4() {
  case_begin B4 "duplicates are a client error, not a 500, and leave one row"
  local u="qa-b4-$(rand 6)" id c n
  id=$(mk_user "$u" "$CAN_USER_PW")
  c=$(jpost /v1/auth/users "$(jq -nc --arg u "$u" --arg p "$CAN_USER_PW" '{username:$u,name:$u,email:($u+"@qa.example.com"),password:$p}')")
  ck "second create with the same username is 4xx (got $c)" 'is4xx "$c"'
  ck "exactly one row for the username" '[ "$(db_count orch users "username='"'$u'"'")" = 1 ]'
  c=$(jpost /v1/auth/users "$(jq -nc --arg u "$u-other" --arg e "$u@qa.example.com" --arg p "$CAN_USER_PW" '{username:$u,name:$u,email:$e,password:$p}')")
  ck "same email under another username is 4xx (got $c)" 'is4xx "$c"'
  rm_user "$id"
  case_end
}

case_B5() {
  case_begin B5 "password change takes effect and the old one stops working"
  local u="qa-b5-$(rand 6)" id c
  id=$(mk_user "$u" "$CAN_USER_PW")
  c=$(req PUT "$ORCH/v1/auth/users/$id" "$TOK" "$(jq -nc --arg p "$CAN_USER_PW2" '{password:$p}')")
  ck "update accepted (got $c)" 'is2xx "$c"'
  ck "new password logs in"  '[ -n "$(tok "$ORCH" "$u" "$CAN_USER_PW2")" ]'
  ck "old password is refused" 'is4xx "$(tok_code "$ORCH" "$u" "$CAN_USER_PW")"'
  ck "stored hash is still bcrypt" 'dbq orch "select password from users where username='"'$u'"'" | grep -qE "^\\\$2[aby]\\\$"'
  rm_user "$id"
  case_end
}

case_B6() {
  case_begin B6 "deleting a user removes it and leaves no orphan rows"
  local u="qa-b6-$(rand 6)" id c tk
  id=$(mk_user "$u" "$CAN_USER_PW")
  jpost "/v1/auth/users/$id/claims" '{"name":"LIST_VM"}' >/dev/null
  tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  c=$(req DELETE "$ORCH/v1/auth/users/$id" "$TOK")
  ck "delete accepted (got $c)" 'is2xx "$c"'
  ck "user can no longer log in" 'is4xx "$(tok_code "$ORCH" "$u" "$CAN_USER_PW")"'
  ck "no users row left" '[ "$(db_count orch users "username='"'$u'"'")" = 0 ]'
  ck "no user_claims rows for the deleted id" '[ "$(db_count orch user_claims "user_id='"'$id'"'")" = 0 ]'
  ck "no user_roles rows for the deleted id"  '[ "$(db_count orch user_roles "user_id='"'$id'"'")" = 0 ]'
  note "a JWT issued before the delete may stay valid until it expires; observed, not asserted: GET with the old token -> $(req GET "$ORCH/v1/auth/users" "$tk")"
  case_end
}

case_B7() {
  case_begin B7 "brute-force guard: repeated bad logins are counted and flagged; state is persisted and a good login clears it"
  local u="qa-b7-$(rand 6)" id i c t0 t1
  id=$(mk_user "$u" "$CAN_USER_PW")
  t0=$(date +%s)
  for i in 1 2 3 4 5 6; do tok_code "$ORCH" "$u" "bad-$(rand 6)" >/dev/null; done
  t1=$(date +%s)
  ck "failed attempts were counted in the database" '[ "$(dbq orch "select failed_login_attempts from users where username='"'$u'"'")" -ge 5 ]'
  ck "blocked flag is set in the database" '[ "$(db_count orch users "username='"'$u'"' and blocked")" = 1 ]'
  ck "attempts past the threshold were slowed down (6 bad logins took $((t1 - t0))s)" '[ $((t1 - t0)) -ge 3 ]'
  c=$(tok_code "$ORCH" "$u" "$CAN_USER_PW")
  # The guard delays failed attempts and flags the account; it does not refuse the right password.
  warn "a flagged account can still log in with the right password (got $c): the guard slows attackers, it does not lock the account" 'is4xx "$c"'
  ck "the blocked flag is cleared by a good login" '[ "$(db_count orch users "username='"'$u'"' and blocked")" = 0 ]'
  ck "failed attempts reset to 0" '[ "$(dbq orch "select failed_login_attempts from users where username='"'$u'"'")" = 0 ]'
  rm_user "$id"
  case_end
}

case_C1() {
  case_begin C1 "role grants access; removing the claim or the role takes it away"
  local u="qa-c1-$(rand 6)" rn="qa-c1-$(rand 5)" uid rid cid tk c
  uid=$(mk_user "$u" "$CAN_USER_PW"); tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  c=$(req GET "$ORCH/v1/auth/roles" "$tk"); note "user without LIST_ROLE -> HTTP $c"
  ck "user without LIST_ROLE is refused on GET /auth/roles (got $c)" '[ "$c" = 401 ] || [ "$c" = 403 ]'
  jpost /v1/auth/roles "$(jq -nc --arg n "$rn" '{name:$n}')" >/dev/null; rid=$(bj .id)
  ck "role created" '[ -n "$rid" ]'
  jpost "/v1/auth/roles/$rid/claims" '{"name":"LIST_ROLE"}' >/dev/null
  c=$(jpost "/v1/auth/users/$uid/roles" "$(jq -nc --arg n "$rn" '{name:$n}')")
  ck "role assigned to the user (got $c)" 'is2xx "$c"'
  tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  ck "same user now gets 200 on GET /auth/roles" '[ "$(req GET "$ORCH/v1/auth/roles" "$tk")" = 200 ]'
  ck "role_claims has the link" '[ "$(db_count orch role_claims "role_id='"'$rid'"'")" = 1 ]'
  cid=$(claim_id LIST_ROLE)
  c=$(req DELETE "$ORCH/v1/auth/roles/$rid/claims/$cid" "$TOK")
  ck "claim removed from the role (got $c)" 'is2xx "$c"'
  tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  c=$(req GET "$ORCH/v1/auth/roles" "$tk")
  ck "access is gone again (got $c)" '[ "$c" = 401 ] || [ "$c" = 403 ]'
  c=$(req DELETE "$ORCH/v1/auth/roles/$rid" "$TOK")
  ck "a role that still has users cannot be deleted (got $c)" '[ "$c" = 400 ]'
  c=$(req DELETE "$ORCH/v1/auth/users/$uid/roles/$rid" "$TOK"); ck "role unassigned from the user (got $c)" 'is2xx "$c"'
  c=$(req DELETE "$ORCH/v1/auth/roles/$rid" "$TOK")
  ck "role deleted once unassigned (got $c)" 'is2xx "$c"'
  ck "no role_claims or user_roles rows left for it" '[ "$(db_count orch role_claims "role_id='"'$rid'"'")" = 0 ] && [ "$(db_count orch user_roles "role_id='"'$rid'"'")" = 0 ]'
  rm_user "$uid"
  case_end
}

case_C2() {
  case_begin C2 "direct user claims grant and revoke access"
  local u="qa-c2-$(rand 6)" uid cid tk c
  uid=$(mk_user "$u" "$CAN_USER_PW")
  c=$(jpost "/v1/auth/users/$uid/claims" '{"name":"LIST_ROLE"}'); ck "claim granted (got $c)" 'is2xx "$c"'
  tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  ck "user can list roles" '[ "$(req GET "$ORCH/v1/auth/roles" "$tk")" = 200 ]'
  cid=$(claim_id LIST_ROLE)
  c=$(req DELETE "$ORCH/v1/auth/users/$uid/claims/$cid" "$TOK"); ck "claim revoked (got $c)" 'is2xx "$c"'
  tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  c=$(req GET "$ORCH/v1/auth/roles" "$tk")
  ck "user can no longer list roles (got $c)" '[ "$c" = 401 ] || [ "$c" = 403 ]'
  rm_user "$uid"
  case_end
}

case_C3() {
  case_begin C3 "built-in roles and claims cannot be deleted or duplicated"
  local rid c n0 n1
  n0=$(db_count orch roles)
  rid=$(oget /v1/auth/roles | jq -r '[.[]|select(.internal==true)][0].id // empty')
  if [ -z "$rid" ]; then case_skip "no internal role present"; case_end; return; fi
  c=$(req DELETE "$ORCH/v1/auth/roles/$rid" "$TOK")
  ck "deleting an internal role is refused (got $c)" 'is4xx "$c"'
  n1=$(db_count orch roles)
  ck "role count unchanged ($n0 -> $n1)" '[ "$n0" = "$n1" ]'
  case_end
}

# ================================================================ Part D - API keys

case_D1() {
  case_begin D1 "API key: authenticates, secret stored hashed, never returned"
  local k="qak$(rand 8)" id c stored
  id=$(mk_key "qa-d1" "$k" "$CAN_KEY_SECRET")
  ck "key created" '[ -n "$id" ]'
  c=$(reqk GET "$ORCH/v1/auth/users" "$k" "$CAN_KEY_SECRET")
  ck "valid key is not 401 (got $c)" '[ "$c" != 401 ]'
  stored=$(dbq orch "select secret from api_keys where id='$id'")
  ck "stored secret is a bcrypt hash" 'echo "$stored" | grep -qE "^\\\$2[aby]\\\$"'
  ck "stored secret is not the secret" '[ "$stored" != "$CAN_KEY_SECRET" ]'
  req GET "$ORCH/v1/auth/api_keys" "$TOK" >/dev/null
  ck "list API keys does not return the secret or its hash" '! grep -qF -e "$CAN_KEY_SECRET" -e "$stored" "$QA_LAST"'
  case_end
}

case_D2() {
  case_begin D2 "API key: wrong secret, revoke, delete"
  local k="qak$(rand 8)" id c
  id=$(mk_key "qa-d2" "$k" "$CAN_KEY_SECRET")
  ck "wrong secret is 401" '[ "$(reqk GET "$ORCH/v1/auth/users" "$k" "x$CAN_KEY_SECRET")" = 401 ]'
  ck "unknown key is 401"  '[ "$(reqk GET "$ORCH/v1/auth/users" "nope$(rand 5)" "$CAN_KEY_SECRET")" = 401 ]'
  c=$(req PUT "$ORCH/v1/auth/api_keys/$id/revoke" "$TOK"); ck "revoke accepted (got $c)" 'is2xx "$c"'
  ck "revoked key is 401" '[ "$(reqk GET "$ORCH/v1/auth/users" "$k" "$CAN_KEY_SECRET")" = 401 ]'
  ck "row is marked revoked in the database" '[ "$(db_count orch api_keys "id='"'$id'"' and revoked")" = 1 ] || [ "$(db_count orch api_keys "id='"'$id'"' and revoked = 1")" = 1 ]'
  c=$(req DELETE "$ORCH/v1/auth/api_keys/$id" "$TOK"); ck "delete accepted (got $c)" 'is2xx "$c"'
  ck "row is gone" '[ "$(db_count orch api_keys "id='"'$id'"'")" = 0 ]'
  case_end
}

case_D3() {
  case_begin D3 "API key expiry is enforced"
  local k="qak$(rand 8)" id exp
  exp=$(date -u -v+4S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '+4 seconds' +%Y-%m-%dT%H:%M:%SZ)
  id=$(mk_key "qa-d3" "$k" "$CAN_KEY_SECRET" "$exp")
  ck "key with a future expiry is created" '[ -n "$id" ]'
  ck "works before expiry" '[ "$(reqk GET "$ORCH/v1/auth/users" "$k" "$CAN_KEY_SECRET")" != 401 ]'
  sleep 6
  ck "refused after expiry" '[ "$(reqk GET "$ORCH/v1/auth/users" "$k" "$CAN_KEY_SECRET")" = 401 ]'
  req DELETE "$ORCH/v1/auth/api_keys/$id" "$TOK" >/dev/null
  case_end
}

# ================================================================ Part E - encryption at rest

case_E1() {
  case_begin E1 "catalog manager credentials: encrypted at rest, never returned by the API, still used correctly"
  local pid kid c
  pid=$(mk_cm "qa-e1p-$(rand 4)" pw "$CAN_CM_PW")
  ck "password manager created, response masks the credentials" '[ -n "$pid" ] && ! grep -qF "$CAN_CM_PW" "$QA_LAST" && [ "$(bj .password)" = "********" ]'
  kid=$(mk_cm "qa-e1k-$(rand 4)" key "$CAN_CM_KEY")
  ck "api-key manager created, response masks the key" '[ -n "$kid" ] && ! grep -qF "$CAN_CM_KEY" "$QA_LAST" && [ "$(bj .api_key)" = "********" ]'
  ck "stored password is ciphertext, not the plaintext" '[ -n "$(dbq orch "select password from catalog_managers where id='"'$pid'"'")" ] && [ "$(dbq orch "select password from catalog_managers where id='"'$pid'"'")" != "$CAN_CM_PW" ]'
  ck "stored api_key is ciphertext, not the plaintext" '[ -n "$(dbq orch "select api_key from catalog_managers where id='"'$kid'"'")" ] && [ "$(dbq orch "select api_key from catalog_managers where id='"'$kid'"'")" != "$CAN_CM_KEY" ]'
  req GET "$ORCH/v1/catalog-managers/$pid" "$TOK" >/dev/null
  ck "GET one never returns the password" '! grep -qF "$CAN_CM_PW" "$QA_LAST" && [ "$(bj .password)" = "********" ]'
  req GET "$ORCH/v1/catalog-managers" "$TOK" >/dev/null
  ck "list never returns a password or key" '! grep -qF -e "$CAN_CM_PW" -e "$CAN_CM_KEY" "$QA_LAST"'
  stub_clear; c=$(cm_revalidate "$pid" pw)
  ck "update without credentials accepted (got $c)" 'is2xx "$c"'
  ck "update response is masked" '! grep -qF "$CAN_CM_PW" "$QA_LAST"'
  ck "the service sent the DECRYPTED password to the manager" 'stub_saw "$CAN_CM_USER:$CAN_CM_PW"'
  stub_clear; cm_revalidate "$kid" key >/dev/null
  ck "the service sent the DECRYPTED api key to the manager" 'stub_saw "$CAN_CM_KEY"'
  req DELETE "$ORCH/v1/catalog-managers/$pid" "$TOK" >/dev/null; req DELETE "$ORCH/v1/catalog-managers/$kid" "$TOK" >/dev/null
  case_end
}

case_E2() {
  case_begin E2 "replacing a credential re-encrypts it; neither the old nor the new plaintext lingers"
  local id c before after
  id=$(mk_cm "qa-e2-$(rand 5)" pw "$CAN_CM_PW")
  before=$(dbq orch "select password from catalog_managers where id='$id'")
  c=$(req PUT "$ORCH/v1/catalog-managers/$id" "$TOK" "$(jq -nc --arg p "$CAN_USER_PW2" --arg u "$QA_STUB_URL" --arg cu "$CAN_CM_USER" \
      '{name:"qa-e2",url:$u,authentication_method:"credentials",username:$cu,password:$p,active:true,global:false}')")
  ck "update accepted (got $c)" 'is2xx "$c"'
  ck "update response does not echo the new password" '! grep -qF "$CAN_USER_PW2" "$QA_LAST"'
  after=$(dbq orch "select password from catalog_managers where id='$id'")
  ck "stored ciphertext changed" '[ -n "$after" ] && [ "$before" != "$after" ] && [ "$after" != "$CAN_USER_PW2" ]'
  ck "new plaintext is not in the database" '! dbdump orch | grep -qF "$CAN_USER_PW2"'
  ck "old plaintext is not in the database" '! dbdump orch | grep -qF "$CAN_CM_PW"'
  stub_clear; cm_revalidate "$id" pw >/dev/null
  ck "the service now sends the new password" 'stub_saw "$CAN_CM_USER:$CAN_USER_PW2"'
  ck "and no longer the old one" '! stub_saw "$CAN_CM_PW"'
  req DELETE "$ORCH/v1/catalog-managers/$id" "$TOK" >/dev/null
  case_end
}

case_E3() {
  case_begin E3 "wrong ENCRYPTION_PRIVATE_KEY: no crash, no leak, no damage; the right key restores everything"
  local id before after c
  id=$(mk_cm "qa-e3-$(rand 5)" pw "$CAN_CM_PW")
  before=$(dbq orch "select password from catalog_managers where id='$id'")
  ENC_KEY_CUR=$ENC_KEY_B; restart_node orch
  ck "node boots with a different key" 'curl -fsS -m 5 "$ORCH/health/probe" >/dev/null'
  c=$(req GET "$ORCH/v1/catalog-managers/$id" "$TOK")
  ck "GET answers without a 5xx (got $c)" '[ "$c" -lt 500 ]'
  ck "wrong key never returns the plaintext" '! grep -qF "$CAN_CM_PW" "$QA_LAST"'
  stub_clear; cm_revalidate "$id" pw >/dev/null
  ck "plaintext is not sent to the manager under the wrong key" '! stub_saw "$CAN_CM_PW"'
  after=$(dbq orch "select password from catalog_managers where id='$id'")
  ck "stored ciphertext untouched by the wrong-key node" '[ "$before" = "$after" ]'
  ENC_KEY_CUR=$ENC_KEY_A; restart_node orch
  stub_clear; cm_revalidate "$id" pw >/dev/null
  ck "original key decrypts the same record again" 'stub_saw "$CAN_CM_USER:$CAN_CM_PW"'
  req DELETE "$ORCH/v1/catalog-managers/$id" "$TOK" >/dev/null
  case_end
}

case_E5() {
  case_begin E5 "no ENCRYPTION_PRIVATE_KEY: stored as before (clear text), nothing breaks; adding a key later encrypts them"
  local n="qa-e5-$(rand 5)" c id e5pw="E5-$(rand 18)"
  ENC_KEY_CUR=""; restart_node orch
  ck "node boots without a key" 'curl -fsS -m 5 "$ORCH/health/probe" >/dev/null'
  c=$(jpost /v1/catalog-managers "$(jq -nc --arg n "$n" --arg u "$QA_STUB_URL" --arg p "$e5pw" '{name:$n,url:$u,authentication_method:"credentials",username:"u",password:$p,active:true,global:false}')")
  ck "creating a manager with a password is accepted, an upgrade must not break (got $c)" 'is2xx "$c"'
  id=$(bj .id)
  ck "the password is not returned by the API" '! grep -qF "$e5pw" "$QA_LAST"'
  ck "the row was stored (clear text, as before)" '[ "$(db_count orch catalog_managers "name='"'$n'"'")" = 1 ]'
  ck "things that need no key still work (user create)" '[ -n "$(mk_user "qa-e5-$(rand 5)" "$CAN_USER_PW")" ]'
  ck "precondition: the password is in clear text in the database" 'dbdump orch | grep -qF "$e5pw"'
  # A key is added later: the existing clear-text value must be encrypted by that start and keep working.
  ENC_KEY_CUR=$ENC_KEY_A; restart_node orch
  ck "node is healthy again with the key" 'curl -fsS -m 5 "$ORCH/health/probe" >/dev/null'
  ck "adding the key encrypted the value created without one" '! dbdump orch | grep -qF "$e5pw"'
  ck "it is stored as ciphertext now" '[ "$(dbq orch "select length(password) from catalog_managers where id='"'$id'"'")" -ge 256 ]'
  stub_clear; cm_revalidate "$id" pw >/dev/null
  ck "and the service still sends the original password to the manager" 'stub_saw "$CAN_CM_USER:$e5pw"'
  ck "a further start changes nothing" 'a=$(dbq orch "select password from catalog_managers where id='"'$id'"'"); restart_node orch; [ "$a" = "$(dbq orch "select password from catalog_managers where id='"'$id'"'")" ]'
  [ -n "$id" ] && req DELETE "$ORCH/v1/catalog-managers/$id" "$TOK" >/dev/null
  ck "test data removed" '! dbdump orch | grep -qF "$e5pw"'
  case_end
}

case_E6() {
  case_begin E6 "upgrade: credentials an older version stored in clear text are encrypted at boot"
  local lpw="Lp-$(rand 18)" lhp="Lh-$(rand 18)" ltk="Lt-$(rand 18)" id="qa-legacy-$(rand 4)"
  dbx orch "insert into catalog_managers (id,name,url,username,password,api_key,active) values ('$id-cm','$id-cm','$QA_STUB_URL','$CAN_CM_USER','$lpw','',true)"
  dbx orch "insert into orchestrator_hosts (id,host,architecture,\"schema\",port,state,enabled,authentication) values ('$id-h','legacy-$id.qa.example.com','arm64','http','5090','unknown',false,'{\"username\":\"svc\",\"password\":\"$lhp\"}')"
  dbx host "insert into reverse_proxy_hosts (id,name,host,port,tls) values ('$id-rp','$id','legacy-rp-$id.qa.example.com','8443','{\"enabled\":true,\"cert\":\"PUBLIC\",\"key\":\"$ltk\"}')"
  local lps="Ls-$(rand 18)"
  dbx orch "insert into catalog_manifests (id,catalog_id,name,version,architecture,provider) values ('$id-man','$id-cat','$id-man','1.0','arm64','{\"type\":\"aws-s3\",\"host\":\"s3.example.com\",\"port\":\"\",\"user\":\"u\",\"password\":\"\",\"api_key\":\"\",\"meta\":{\"bucket\":\"vm-images\",\"secret_key\":\"$lps\"}}')"
  ck "precondition: the four secrets are in clear text" 'dbdump orch | grep -qF "$lpw" && dbdump orch | grep -qF "$lhp" && dbdump host | grep -qF "$ltk" && dbdump orch | grep -qF "$lps"'
  restart_node orch; restart_node host
  ck "catalog manager password is encrypted after boot" '! dbdump orch | grep -qF "$lpw"'
  ck "host authentication is encrypted after boot" '! dbdump orch | grep -qF "$lhp"'
  ck "catalog provider secret (S3 secret key) is encrypted after boot" '! dbdump orch | grep -qF "$lps"'
  ck "provider column is sealed and keeps its non-secret meta readable" 'dbq orch "select provider from catalog_manifests where id='"'$id-man'"'" | grep -q "enc:v1:" && dbq orch "select provider from catalog_manifests where id='"'$id-man'"'" | grep -q vm-images'
  ck "reverse proxy TLS key is encrypted after boot" '! dbdump host | grep -qF "$ltk"'
  ck "host authentication carries the sealed envelope" 'dbq orch "select authentication from orchestrator_hosts where id='"'$id-h'"'" | grep -q "enc:v1:"'
  ck "TLS column carries the sealed envelope, the certificate stays readable" 'dbq host "select tls from reverse_proxy_hosts where id='"'$id-rp'"'" | grep -q "enc:v1:" && dbq host "select tls from reverse_proxy_hosts where id='"'$id-rp'"'" | grep -q PUBLIC'
  stub_clear; cm_revalidate "$id-cm" pw >/dev/null
  ck "the migrated password still reaches the manager in clear" 'stub_saw "$CAN_CM_USER:$lpw"'
  ck "host list still reads the migrated row (200)" '[ "$(req GET "$ORCH/v1/orchestrator/hosts" "$TOK")" = 200 ]'
  ck "a second boot changes nothing (idempotent)" 'a=$(dbq orch "select authentication from orchestrator_hosts where id='"'$id-h'"'"); restart_node orch; [ "$a" = "$(dbq orch "select authentication from orchestrator_hosts where id='"'$id-h'"'")" ]'
  dbx orch "delete from orchestrator_hosts where id='$id-h'"; dbx orch "delete from catalog_managers where id='$id-cm'"; dbx orch "delete from catalog_manifests where id='$id-man'"; dbx host "delete from reverse_proxy_hosts where id='$id-rp'"
  case_end
}

case_E7() {
  case_begin E7 "host-only node with no ENCRYPTION_PRIVATE_KEY: sqlite generates a private local key, postgres stores as before"
  local c id mode keyfile="$QA_TMP/$ENGINE-host-data/credentials.key"
  ENC_KEY_CUR=""; restart_node host
  ck "host node boots without a key" 'curl -fsS -m 5 "$HOST/health/probe" >/dev/null'
  c=$(req POST "$HOST/v1/reverse-proxy/hosts" "$TOK_HOST" "$(jq -nc --arg k "$CAN_TLS_KEY" '{name:"qa-e7",host:"qa-e7.example.com",port:"9443",tls:{enabled:true,cert:"qa-cert",key:$k},http_routes:[{path:"/",target_host:"127.0.0.1",target_port:"9"}]}')")
  if [ "$ENGINE" = sqlite ]; then
    if ! is2xx "$c"; then
      if grep -q ENCRYPTION_PRIVATE_KEY "$QA_LAST"; then ck "a host-only sqlite node must not refuse a TLS key (got $c)" 'false'
      else note "create returned $c: $(head -c 200 "$QA_LAST")"; case_skip "reverse proxy not usable on this node"; fi
    else
      id=$(bj .id)
      ck "TLS key accepted with no explicit key" 'is2xx "$c"'
      ck "a local key file was created in the data folder" '[ -f "$keyfile" ]'
      mode=$(stat -f %Lp "$keyfile" 2>/dev/null || stat -c %a "$keyfile")
      ck "the key file is private to its owner (mode $mode)" '[ "$mode" = 600 ]'
      ck "the TLS private key is not in the host database" '! dbdump host | grep -qF "$CAN_TLS_KEY"'
      ck "the column carries the sealed envelope" 'dbq host "select tls from reverse_proxy_hosts where id='"'$id'"'" | grep -q "enc:v1:"'
      restart_node host
      ck "after a restart the same local key still reads it back (200)" '[ "$(req GET "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST")" = 200 ]'
      req DELETE "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST" >/dev/null
    fi
  else
    if is2xx "$c"; then
      id=$(bj .id)
      ck "postgres host with no key stores the TLS key as before (accepted)" 'is2xx "$c"'
      ck "no local key file was invented for a postgres node" '[ ! -f "$keyfile" ]'
      req DELETE "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST" >/dev/null
      ck "test data removed, so no clear text canary stays behind" '! dbdump host | grep -qF "$CAN_TLS_KEY"'
    else
      note "create returned $c: $(head -c 200 "$QA_LAST")"; case_skip "reverse proxy not usable on this node"
    fi
  fi
  ENC_KEY_CUR=$ENC_KEY_A; restart_node host
  case_end
}


case_E4() {
  case_begin E4 "plaintext scan: no canary secret in any table"
  local u="qa-e4-$(rand 6)" uid kid cm cmk
  uid=$(mk_user "$u" "$CAN_USER_PW"); kid=$(mk_key "qa-e4" "qak$(rand 6)" "$CAN_KEY_SECRET"); cm=$(mk_cm "qa-e4-$(rand 4)" pw "$CAN_CM_PW"); cmk=$(mk_cm "qa-e4k-$(rand 4)" key "$CAN_CM_KEY")
  dbdump orch >"$QA_TMP/$ENGINE-orch.dump"; dbdump host >"$QA_TMP/$ENGINE-host.dump"
  ck "dump is non-trivial" '[ "$(wc -c <"$QA_TMP/$ENGINE-orch.dump")" -gt 1000 ]'
  for c in CAN_USER_PW CAN_USER_PW2 CAN_KEY_SECRET CAN_CM_PW CAN_CM_KEY ROOT_PW; do
    ck "$c is absent from the orchestrator database" '! grep -qF "$(eval echo \$$c)" "$QA_TMP/$ENGINE-orch.dump"'
  done
  ck "root password is absent from the host database" '! grep -qF "$ROOT_PW" "$QA_TMP/$ENGINE-host.dump"'
  rm_user "$uid"; req DELETE "$ORCH/v1/auth/api_keys/$kid" "$TOK" >/dev/null; req DELETE "$ORCH/v1/catalog-managers/$cm" "$TOK" >/dev/null; req DELETE "$ORCH/v1/catalog-managers/$cmk" "$TOK" >/dev/null
  case_end
}

# ================================================================ Part F - settings

case_F1() {
  case_begin F1 "settings: definitions, set, read back, clear, survive a restart"
  local key def val c
  def=$(oget /v1/settings/definitions | jq -c '[.definitions[]|select((.requires_restart|not) and (.default_value!=""))][0] // empty')
  ck "definitions are seeded" '[ "$(oget /v1/settings/definitions | jq ".definitions|length")" -ge 1 ]'
  if [ -z "$def" ]; then case_skip "no restart-free setting with a default to exercise"; case_end; return; fi
  key=$(echo "$def" | jq -r .key); val=$(echo "$def" | jq -r .default_value)
  c=$(req PUT "$ORCH/v1/orchestrator/settings/values/$key" "$TOK" "$(jq -nc --arg v "$val" '{value:$v}')")
  ck "set $key accepted (got $c)" 'is2xx "$c"'
  ck "value readable via /settings/values" '[ -n "$(oget /v1/settings/values | jq -r --arg k "$key" "[.values[]|select(.key==\$k)][0]|tojson")" ]'
  ck "a setting_values row exists" '[ "$(db_count orch setting_values "key='"'$key'"'")" -ge 1 ]'
  restart_node orch
  ck "value survives a restart" '[ "$(db_count orch setting_values "key='"'$key'"'")" -ge 1 ]'
  c=$(req DELETE "$ORCH/v1/orchestrator/settings/values/$key" "$TOK"); ck "clear accepted (got $c)" 'is2xx "$c"'
  ck "row removed after clear" '[ "$(db_count orch setting_values "key='"'$key'"'")" = 0 ]'
  case_end
}

case_F2() {
  case_begin F2 "settings sync endpoint is reachable and records state"
  local c; c=$(jpost /v1/orchestrator/settings/sync '{"target":"all"}')
  ck "sync accepted with no hosts (got $c)" 'is2xx "$c"'
  ck "node still healthy" 'curl -fsS -m 5 "$ORCH/health/probe" >/dev/null'
  case_end
}

# ================================================================ Part I - other tables, CRUD round trips

case_I1() {
  case_begin I1 "user configs: create, read, update, delete (per user)"
  local u="qa-i1-$(rand 6)" uid tk id c
  uid=$(mk_user "$u" "$CAN_USER_PW"); tk=$(tok "$ORCH" "$u" "$CAN_USER_PW")
  c=$(req POST "$ORCH/v1/user/configs" "$tk" '{"slug":"qa-i1","name":"QA I1","type":"string","value":"one"}')
  ck "create accepted (got $c)" 'is2xx "$c"'; id=$(bj .id)
  ck "row in user_configs" '[ "$(db_count orch user_configs "slug='"'qa-i1'"'")" -ge 1 ]'
  c=$(req PUT "$ORCH/v1/user/configs/$id" "$tk" '{"value":"two"}'); ck "update accepted (got $c)" 'is2xx "$c"'
  req GET "$ORCH/v1/user/configs/$id" "$tk" >/dev/null; ck "update visible on read" '[ "$(bj .value)" = two ]'
  c=$(req DELETE "$ORCH/v1/user/configs/$id" "$tk"); ck "delete accepted (got $c)" 'is2xx "$c"'
  rm_user "$uid"
  case_end
}

case_I2() {
  case_begin I2 "packer templates: CRUD and JSON columns round-trip"
  local id c
  id="qa-i2-$(rand 5)"
  c=$(jpost /v1/templates/packer "$(jq -nc --arg id "$id" '{id:$id,"name":"qa-i2","description":"d","packer_folder":"/tmp/qa-i2","variables":{"a":"1","b":"2"},"addons":["x","y"],"specs":{"cpu":"2"},"defaults":{"k":"v"}}')")
  ck "create accepted (got $c)" 'is2xx "$c"'; id=$(bj .id)
  req GET "$ORCH/v1/templates/packer/$id" "$TOK" >/dev/null
  ck "variables map round-trips" '[ "$(bj ".variables.b")" = 2 ]'
  ck "addons array round-trips in order" '[ "$(bj ".addons|join(\",\")")" = "x,y" ]'
  c=$(req PUT "$ORCH/v1/templates/packer/$id" "$TOK" "$(jq -nc --arg id "$id" '{id:$id,name:"qa-i2",description:"d2",packer_folder:"/tmp/qa-i2",variables:{a:"9"}}')")
  ck "update accepted (got $c)" 'is2xx "$c"'
  req GET "$ORCH/v1/templates/packer/$id" "$TOK" >/dev/null; ck "update visible on read" '[ "$(bj .description)" = d2 ]'
  c=$(req DELETE "$ORCH/v1/templates/packer/$id" "$TOK"); ck "delete accepted (got $c)" 'is2xx "$c"'
  ck "row removed" '[ "$(db_count orch packer_templates "name='"'qa-i2'"'")" = 0 ]'
  case_end
}

case_I3() {
  case_begin I3 "reverse proxy hosts on the host node: CRUD, nested routes, TLS key at rest"
  local id c
  c=$(req POST "$HOST/v1/reverse-proxy/hosts" "$TOK_HOST" "$(jq -nc --arg k "$CAN_TLS_KEY" '{name:"qa-i3",host:"qa-i3.example.com",port:"8443",tls:{enabled:true,cert:"qa-cert",key:$k},http_routes:[{path:"/api",target_host:"127.0.0.1",target_port:"9"}]}')")
  if ! is2xx "$c"; then note "create returned $c: $(head -c 200 "$QA_LAST")"; case_skip "reverse proxy not usable on this node"; case_end; return; fi
  id=$(bj .id)
  ck "row in reverse_proxy_hosts" '[ "$(db_count host reverse_proxy_hosts)" -ge 1 ]'
  ck "http route was stored with the host" '[ "$(bj ".http_routes|length")" -ge 1 ]'
  req GET "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST" >/dev/null
  ck "route survives the read" '[ "$(bj ".http_routes|length")" -ge 1 ]'
  ck "TLS private key is not in the host database" '! dbdump host | grep -qF "$CAN_TLS_KEY"'
  ck "TLS column carries the sealed envelope and keeps the certificate readable" 'dbq host "select tls from reverse_proxy_hosts where id='"'$id'"'" | grep -q "enc:v1:" && dbq host "select tls from reverse_proxy_hosts where id='"'$id'"'" | grep -q qa-cert'
  ck "the proxy still reads its own key back (GET host stays 200)" '[ "$(req GET "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST")" = 200 ]'
  req GET "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST" >/dev/null
  ck "the API never returns the TLS private key (GET)" '! grep -qF "$CAN_TLS_KEY" "$QA_LAST"'
  ck "the key is shown as the mask and the certificate stays readable" '[ "$(bj .tls.key)" = "********" ] && [ "$(bj .tls.cert)" = qa-cert ]'
  c=$(req POST "$HOST/v1/reverse-proxy/hosts" "$TOK_HOST" "$(jq -nc '{name:"qa-i3-mask",host:"qa-i3m.example.com",port:"8444",tls:{enabled:true,cert:"c",key:"********"},http_routes:[{path:"/",target_host:"127.0.0.1",target_port:"9"}]}')")
  ck "creating a host with the masked placeholder as key is refused (got $c)" 'is4xx "$c"'
  c=$(req PUT "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST" "$(jq -nc '{name:"qa-i3",host:"qa-i3.example.com",port:"8443",tls:{enabled:true,cert:"qa-cert",key:"********"}}')")
  ck "updating with the masked key (a response sent back) is accepted (got $c)" 'is2xx "$c"'
  ck "the update response does not return the key either" '! grep -qF "$CAN_TLS_KEY" "$QA_LAST"'
  ck "the stored key was kept: still sealed, mask not stored" 'dbq host "select tls from reverse_proxy_hosts where id='"'$id'"'" | grep -q "enc:v1:" && ! dbq host "select tls from reverse_proxy_hosts where id='"'$id'"'" | grep -qF "********"'
  ck "no key leaks into the database after the update" '! dbdump host | grep -qF "$CAN_TLS_KEY"'
  c=$(req DELETE "$HOST/v1/reverse-proxy/hosts/$id" "$TOK_HOST"); ck "delete accepted (got $c)" 'is2xx "$c"'
  ck "child routes removed with the host" '[ "$(db_count host reverse_proxy_hosts "id='"'$id'"'")" = 0 ]'
  case_end
}

# ================================================================ Part K - concurrency and consistency

case_K1() {
  case_begin K1 "30 concurrent user creates: all succeed, unique ids, no lost rows"
  local p="qa-k1-$(rand 4)" i n ok=0
  local pids=()
  for i in $(seq 1 30); do
    ( curl -sS -m 60 -o "$QA_TMP/k1-$i" -w '%{http_code}' -X POST "$ORCH/v1/auth/users" -H "Authorization: Bearer $TOK" \
        -H 'Content-Type: application/json' -d "$(jq -nc --arg u "$p-$i" --arg pw "$CAN_USER_PW" '{username:$u,name:$u,email:($u+"@qa.example.com"),password:$pw}')" >"$QA_TMP/k1-$i.code" ) &
    pids+=($!)
  done; wait "${pids[@]}"
  for i in $(seq 1 30); do is2xx "$(cat "$QA_TMP/k1-$i.code")" && ok=$((ok + 1)); done
  ck "30/30 accepted ($ok)" '[ "$ok" = 30 ]'
  n=$(db_count orch users "username like '$p-%'")
  ck "30 rows stored ($n)" '[ "$n" = 30 ]'
  ck "ids are unique" '[ "$(dbq orch "select count(distinct id) from users where username like '"'$p-%'"'")" = 30 ]'
  ck "no 5xx among the responses" '! cat "$QA_TMP"/k1-*.code | grep -q "^5"'
  for i in $(seq 1 30); do jq -r '.id // empty' "$QA_TMP/k1-$i" | while read -r id; do rm_user "$id"; done; done
  case_end
}

case_K2() {
  case_begin K2 "the same username created 15 times at once: exactly one wins, none is a 500"
  local u="qa-k2-$(rand 6)" i win=0 srv=0 c pids=()
  for i in $(seq 1 15); do
    ( curl -sS -m 60 -o /dev/null -w '%{http_code}' -X POST "$ORCH/v1/auth/users" -H "Authorization: Bearer $TOK" \
        -H 'Content-Type: application/json' -d "$(jq -nc --arg u "$u" --arg e "$u-$i@qa.example.com" --arg pw "$CAN_USER_PW" '{username:$u,name:$u,email:$e,password:$pw}')" >"$QA_TMP/k2-$i.code" ) &
    pids+=($!)
  done; wait "${pids[@]}"
  for i in $(seq 1 15); do c=$(cat "$QA_TMP/k2-$i.code"); is2xx "$c" && win=$((win + 1)); [ "$c" -ge 500 ] && srv=$((srv + 1)); done
  ck "exactly one create succeeded ($win)" '[ "$win" = 1 ]'
  ck "no 5xx ($srv)" '[ "$srv" = 0 ]'
  ck "one row in the table" '[ "$(db_count orch users "username='"'$u'"'")" = 1 ]'
  rm_user "$(dbq orch "select id from users where username='$u'")"
  case_end
}

# ================================================================ Part G - hosts

REG_DONE=0; HOST_ID=""
ensure_host() { # register the host node with the orchestrator once; sets HOST_ID
  [ -n "$HOST_ID" ] && return 0
  [ "$REG_DONE" = 1 ] && return 1
  REG_DONE=1
  local tkn envs=() l
  jpost /v1/orchestrator/enrollment-token '{"host_name":"qa-host","ttl_minutes":30}' >/dev/null; tkn=$(bj .token)
  [ -n "$tkn" ] || { log "    no enrollment token"; return 1; }
  while IFS= read -r l; do envs+=("$l"); done < <(node_env host)
  env "${envs[@]}" BASE_URL="http://127.0.0.1:$QA_HOST_PORT" "$QA_BIN" register-with-orchestrator \
    --orchestrator-url="http://127.0.0.1:$QA_ORCH_PORT" --orchestrator-token="$tkn" --host-name=qa-host --port="$QA_HOST_PORT" \
    >"$QA_TMP/$ENGINE-register.log" 2>&1 || { log "    register-with-orchestrator failed:"; tail -n 8 "$QA_TMP/$ENGINE-register.log" >&2; return 1; }
  HOST_ID=$(oget /v1/orchestrator/hosts | jq -r '[.[]|select(.host=="qa-host" or .name=="qa-host" or ((.host//"")|test("127.0.0.1|localhost")))][0].id // empty')
  [ -n "$HOST_ID" ]
}

case_G1() {
  case_begin G1 "enrollment token, host registration, host row and resources stored"
  local tkn
  jpost /v1/orchestrator/enrollment-token '{"host_name":"qa-g1","ttl_minutes":5}' >/dev/null; tkn=$(bj .token)
  ck "token minted" '[ -n "$tkn" ]'
  ck "token row stored" '[ "$(db_count orch orchestrator_enrollment_tokens)" -ge 1 ]'
  ck "token validates" 'is2xx "$(curl -sS -o /dev/null -w "%{http_code}" "$ORCH/v1/orchestrator/enrollment-token/$tkn/validate")"'
  if [ "$(uname -s)" != Darwin ]; then case_skip "registration is macOS-only"; case_end; return; fi
  ensure_host; ck "host registered with the orchestrator" '[ -n "$HOST_ID" ]'
  [ -n "$HOST_ID" ] || { case_end; return; }
  ck "orchestrator_hosts row exists" '[ "$(db_count orch orchestrator_hosts "id='"'$HOST_ID'"'")" = 1 ]'
  ck "host reports healthy/enabled in the API" '[ -n "$(oget /v1/orchestrator/hosts | jq -r --arg i "$HOST_ID" ".[]|select(.id==\$i)|.state // .status // \"x\"")" ]'
  ck "host credentials carry the sealed envelope" 'dbq orch "select authentication from orchestrator_hosts where id='"'$HOST_ID'"'" | grep -q "enc:v1:"'
  ck "no host credential is stored in clear text" '! dbq orch "select authentication from orchestrator_hosts where id='"'$HOST_ID'"'" | grep -oE "\"(api_key|password)\": *\"[^\"]*\"" | grep -vq "enc:v1:"'
  ck "the registered host is still readable through the API (decrypts on read)" '[ "$(req GET "$ORCH/v1/orchestrator/hosts/$HOST_ID" "$TOK")" = 200 ]'
  case_end
}

case_G2() {
  case_begin G2 "host disable/enable persists"
  ensure_host || { case_skip "no registered host (see G1)"; case_end; return; }
  local c
  c=$(req PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/disable" "$TOK"); ck "disable accepted (got $c)" 'is2xx "$c"'
  ck "disabled in the API" '[ "$(oget "/v1/orchestrator/hosts/$HOST_ID" | jq -r "(.enabled // .state // \"\")|tostring")" != true ]'
  c=$(req PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/enable" "$TOK"); ck "enable accepted (got $c)" 'is2xx "$c"'
  case_end
}

case_G3() {
  case_begin G3 "bad enrollment tokens are refused"
  curl -sS -o "$QA_LAST" "$ORCH/v1/orchestrator/enrollment-token/not-a-token-$(rand 8)/validate"
  ck "unknown token does not validate (valid=false)" '[ "$(bj .valid)" = false ]'
  ck "minting needs authentication (401)" '[ "$(curl -s -o /dev/null -w "%{http_code}" -X POST "$ORCH/v1/orchestrator/enrollment-token" -H "Content-Type: application/json" -d "{\"host_name\":\"x\"}")" = 401 ]'
  ck "empty host_name is a client error" 'is4xx "$(jpost /v1/orchestrator/enrollment-token "{}")"'
  case_end
}

# ================================================================ Part H - VMs (need Parallels Desktop)

QA_VM="qa-sql-$(rand 5)"; VM_ID=""
vm_prereq() {
  [ "$QA_NO_VM" = 1 ] && { case_skip "QA_NO_VM=1"; return 1; }
  command -v prlctl >/dev/null || { case_skip "prlctl not installed"; return 1; }
  ensure_host || { case_skip "no registered host (see G1)"; return 1; }
  return 0
}
wait_vm() { # wait_vm <name> [timeout] -> sets VM_ID once the orchestrator lists it
  local i=0 t=${2:-180}
  while [ "$i" -lt "$t" ]; do
    VM_ID=$(oget /v1/orchestrator/machines 2>/dev/null | jq -r --arg n "$1" '[.[]|select((.Name//.name)==$n)][0]|(.ID//.id)//empty')
    [ -n "$VM_ID" ] && return 0; sleep 3; i=$((i + 3))
  done; return 1
}

case_H1() {
  case_begin H1 "a VM created on the host appears in the orchestrator and in its table"
  local t0
  vm_prereq || { case_end; return; }
  prlctl create "$QA_VM" --distribution linux --no-hdd >"$QA_TMP/prlctl-create.log" 2>&1 || { note "prlctl create failed: $(tail -n 3 "$QA_TMP/prlctl-create.log")"; CASE_FAIL=1; case_end; return; }
  t0=$(date +%s)
  ck "orchestrator lists the VM within 120s (refetch interval is 20s here)" 'wait_vm "$QA_VM" 120'
  note "the VM reached the orchestrator after $(( $(date +%s) - t0 ))s; a host event would make it near-instant, the periodic refetch makes it up to 20s"
  ck "virtual_machines row exists" '[ "$(db_count orch virtual_machines "name='"'$QA_VM'"'")" -ge 1 ]'
  ck "host API lists it too" '[ -n "$(hget /v1/machines | jq -r --arg n "$QA_VM" "[.[]|select((.Name//.name)==\$n)][0]|tojson")" ]'
  case_end
}

case_H2() {
  case_begin H2 "VM updates through the orchestrator reach Parallels and the stored row"
  vm_prereq || { case_end; return; }
  [ -n "$VM_ID" ] || wait_vm "$QA_VM" 60 || { case_skip "VM from H1 not present"; case_end; return; }
  local c cpus
  c=$(req PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID/set" "$TOK" '{"operations":[{"group":"cpu","operation":"set","value":"2"}]}')
  ck "cpu set accepted (got $c)" 'is2xx "$c"'
  cpus=$(prlctl list -i "$QA_VM" 2>/dev/null | sed -nE 's/^ *cpu .*cpus=([0-9]+).*/\1/p' | head -1)
  ck "Parallels reports 2 cpus (got ${cpus:-none})" '[ "$cpus" = 2 ]'
  c=$(req PUT "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID/rename" "$TOK" "$(jq -nc --arg n "$QA_VM-r" '{current_name:"'"$QA_VM"'",new_name:$n}')")
  if is2xx "$c"; then QA_VM="$QA_VM-r"; ck "renamed VM shows up in the orchestrator" 'wait_vm "$QA_VM" 120'
  else note "rename returned $c: $(head -c 200 "$QA_LAST")"; fi
  restart_node orch
  local w=0
  while [ "$w" -lt 30 ] && [ "$(db_count orch virtual_machines "name='"'$QA_VM'"'")" != 1 ]; do sleep 2; w=$((w + 2)); done
  ck "VM and its new name survive an orchestrator restart (waited ${w}s)" '[ "$(db_count orch virtual_machines "name='"'$QA_VM'"'")" -ge 1 ]'
  if [ "$(db_count orch virtual_machines "name='"'$QA_VM'"'")" != 1 ]; then
    note "expected name: $QA_VM"
    note "orchestrator table: $(dbq orch "select name from virtual_machines" 2>&1 | tr '\n' ' ')"
    note "host API: $(hget /v1/machines 2>&1 | jq -r '[.[]|(.Name//.name)]|join(" ")' 2>&1)"
    note "Parallels: $(prlctl list -a 2>/dev/null | awk 'NR>1{print $NF}' | tr '\n' ' ')"
  fi
  case_end
}

case_H3() {
  case_begin H3 "snapshots: create, list, delete keep vm_snapshots in step; VM delete cleans up"
  vm_prereq || { case_end; return; }
  [ -n "$VM_ID" ] || wait_vm "$QA_VM" 60 || { case_skip "VM from H1 not present"; case_end; return; }
  local c sid n0 n1 n
  n0=$(db_count orch vm_snapshots)
  c=$(req POST "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID/snapshots" "$TOK" '{"snapshot_name":"qa-snap","snapshot_description":"qa"}')
  ck "snapshot create accepted (got $c)" 'is2xx "$c"'; sid=$(bj '.snapshot_id // .id')
  snap_listed() { oget "/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID/snapshots" 2>/dev/null | jq -r "tojson" | grep -q qa-snap; }
  if snap_listed; then ck "snapshot appears in the list straight away" 'true'
  else
    warn "snapshot is listed straight after create (the orchestrator's list was empty until its next refresh)" 'false'
    n=0; while [ "$n" -lt 60 ] && ! snap_listed; do sleep 3; n=$((n + 3)); done
    ck "snapshot appears in the list after a refresh (waited ${n}s)" 'snap_listed'
  fi
  n1=$(db_count orch vm_snapshots); note "vm_snapshots rows $n0 -> $n1 (the table is a cache; may fill on refresh)"
  [ -n "$sid" ] && { c=$(req DELETE "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID/snapshots/$sid" "$TOK"); ck "snapshot delete accepted (got $c)" 'is2xx "$c"'; }
  c=$(req DELETE "$ORCH/v1/orchestrator/hosts/$HOST_ID/machines/$VM_ID" "$TOK"); ck "VM delete accepted (got $c)" 'is2xx "$c"'
  sleep 5
  ck "Parallels no longer has the VM" '! prlctl list -a 2>/dev/null | grep -qF "$QA_VM"'
  ck "virtual_machines row removed" '[ "$(db_count orch virtual_machines "name='"'$QA_VM'"'")" = 0 ]'
  prlctl delete "$QA_VM" >/dev/null 2>&1
  case_end
}

# ================================================================ Part J - persistence

case_J1() {
  case_begin J1 "restart both nodes: users, keys, roles, catalog managers and settings are all intact"
  local u="qa-j1-$(rand 6)" k="qak$(rand 8)" uid kid cm rid
  uid=$(mk_user "$u" "$CAN_USER_PW"); kid=$(mk_key "qa-j1" "$k" "$CAN_KEY_SECRET"); cm=$(mk_cm "qa-j1-$(rand 4)" pw "$CAN_CM_PW")
  jpost /v1/auth/roles "$(jq -nc --arg n "qa-j1-$(rand 5)" '{name:$n}')" >/dev/null; rid=$(bj .id)
  local counts_before counts_after
  counts_before=$(for t in users roles claims api_keys catalog_managers; do printf '%s=%s ' "$t" "$(db_count orch "$t")"; done)
  restart_node orch; restart_node host
  counts_after=$(for t in users roles claims api_keys catalog_managers; do printf '%s=%s ' "$t" "$(db_count orch "$t")"; done)
  ck "row counts identical ($counts_before| vs $counts_after)" '[ "$counts_before" = "$counts_after" ]'
  ck "user still logs in" '[ -n "$(tok "$ORCH" "$u" "$CAN_USER_PW")" ]'
  ck "API key still authenticates" '[ "$(reqk GET "$ORCH/v1/auth/users" "$k" "$CAN_KEY_SECRET")" != 401 ]'
  stub_clear; cm_revalidate "$cm" pw >/dev/null
  ck "catalog manager credentials still decrypt after the restart" 'stub_saw "$CAN_CM_USER:$CAN_CM_PW"'
  ck "role still there" '[ "$(db_count orch roles "id='"'$rid'"'")" = 1 ]'
  ck "root still logs in on the host node" '[ -n "$TOK_HOST" ]'
  rm_user "$uid"; req DELETE "$ORCH/v1/auth/api_keys/$kid" "$TOK" >/dev/null; req DELETE "$ORCH/v1/catalog-managers/$cm" "$TOK" >/dev/null; req DELETE "$ORCH/v1/auth/roles/$rid" "$TOK" >/dev/null
  case_end
}

# ================================================================ Part M / S - engine specific

case_M1() {
  case_begin M1 "postgres: a wrong DSN fails fast and never leaks its password"
  [ "$ENGINE" = postgres ] || { case_skip "postgres only"; case_end; return; }
  local bad="Bad-$(rand 14)" envs=() l rc
  while IFS= read -r l; do envs+=("$l"); done < <(node_env orch)
  env "${envs[@]}" API_PORT=5199 "DB_DSN=postgres://$QA_PG_USER:$bad@$QA_PG_HOST:$QA_PG_PORT/qa_orch?sslmode=disable" \
    "$QA_BIN" api >"$QA_TMP/pg-baddsn.log" 2>&1 &
  local pid=$! i=0
  while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 30 ]; do sleep 1; i=$((i + 1)); done
  if kill -0 "$pid" 2>/dev/null; then kill "$pid" 2>/dev/null; rc=still-running; else wait "$pid"; rc=$?; fi
  ck "service refused to run on a bad DSN (state: $rc)" '[ "$rc" != still-running ] && [ "$rc" != 0 ]'
  ck "bad password is not in the log" '! grep -qF "$bad" "$QA_TMP/pg-baddsn.log"'
  ck "good password is not in the log" '! pg_pw_in "$QA_TMP/pg-baddsn.log"'
  ck "log says why it stopped" 'grep -qiE "database|postgres|connect|auth" "$QA_TMP/pg-baddsn.log"'
  case_end
}

case_S1() {
  case_begin S1 "sqlite: database file is private and concurrent writers did not corrupt it"
  [ "$ENGINE" = sqlite ] || { case_skip "sqlite only"; case_end; return; }
  local mode
  mode=$(stat -f %Lp "$QA_TMP/sqlite-orch.db" 2>/dev/null || stat -c %a "$QA_TMP/sqlite-orch.db")
  ck "orchestrator DB file is owner-only (mode $mode)" '[ "${mode: -2}" = 00 ]'
  local f m2
  for f in "$QA_TMP/sqlite-orch.db-wal" "$QA_TMP/sqlite-orch.db-shm" "$QA_TMP/sqlite-host.db"; do
    [ -f "$f" ] || continue
    m2=$(stat -f %Lp "$f" 2>/dev/null || stat -c %a "$f")
    ck "$(basename "$f") is owner-only (mode $m2)" '[ "${m2: -2}" = 00 ]'
  done
  ck "integrity_check is ok" '[ "$(sqlite3 "$QA_TMP/sqlite-orch.db" "pragma integrity_check")" = ok ]'
  ck "foreign_key_check reports nothing" '[ -z "$(sqlite3 "$QA_TMP/sqlite-orch.db" "pragma foreign_key_check")" ]'
  case_end
}

case_Z1() {
  case_begin Z1 "logs: no canary secret in either node's log"
  local c
  for c in CAN_USER_PW CAN_USER_PW2 CAN_KEY_SECRET CAN_CM_PW CAN_CM_KEY CAN_TLS_KEY ROOT_PW JWT_SECRET; do
    ck "$c is absent from both logs" '! grep -qF "$(eval echo \$$c)" "$QA_TMP/$ENGINE-orch.log" "$QA_TMP/$ENGINE-host.log"'
  done
  [ "$ENGINE" = postgres ] && ck "database password is absent from both logs" '! pg_pw_in "$QA_TMP/$ENGINE-orch.log" "$QA_TMP/$ENGINE-host.log"'
  ck "no unrecovered panic in either log" '! grep -qiE "panic:|fatal error" "$QA_TMP/$ENGINE-orch.log" "$QA_TMP/$ENGINE-host.log"'
  case_end
}

# ================================================================ Part U - upgrade from a JSON data.json

# secrets_of <file> <jq selector yielding strings>: one secret per line (multi-line PEMs reduced to one body line).
# Written owner-only and never printed; the checks only grep for them.
legacy_secrets() {
  ( umask 077; jq -r "[$2] | map(select(type==\"string\" and length>=6))
      | map(if contains(\"\\n\") then (split(\"\\n\") | map(select(length>=20)) | .[0]) else . end)
      | map(select(. != null)) | unique | .[]" "$1" >"$3" 2>/dev/null )
}

case_U1() {
  case_begin U1 "upgrade from a legacy JSON data.json: imported once, credentials encrypted, data readable"
  local src=${QA_LEGACY_JSON:-$REPO_ROOT/.local/old_data/debug_orchestrator/data.json}
  local dir="$QA_TMP/$ENGINE-orch-data" sd="$QA_TMP/legacy" u h exp n a b c
  [ -f "$src" ] || { case_skip "no legacy data.json at $src (set QA_LEGACY_JSON)"; case_end; return; }
  jq -e . "$src" >/dev/null 2>&1 || { case_skip "the legacy file is not plain JSON (an encrypted store is not covered by this case)"; case_end; return; }
  mkdir -p "$sd"; chmod 700 "$sd"
  legacy_secrets "$src" '.catalog_managers[]?|(.password,.api_key)' "$sd/cm"
  legacy_secrets "$src" '.orchestrator_hosts[]?|.authentication|(.password,.api_key)' "$sd/host"
  legacy_secrets "$src" '(.reverse_proxy_hosts[]?|.tls.key), (.orchestrator_hosts[]?|.reverse_proxy_hosts[]?|.tls.key)' "$sd/tls"
  legacy_secrets "$src" '.catalog_manifests[]?|.provider|(.password,.api_key,((.meta//{})|to_entries[]|select(.key|test("secret|token|password|access_key|api_key|sas";"i"))|.value))' "$sd/prov"
  # Short secrets (an S3 access key can be 7 characters) also occur as ordinary words elsewhere in a database, so
  # the whole-database and log scans use only the long ones; every secret is still checked in its own column.
  { cat "$sd"/cm "$sd"/host "$sd"/tls; awk 'length>=12' "$sd/prov"; } >"$sd/all"
  note "legacy file: $(jq -r '"users=\(.users|length) api_keys=\(.api_keys|length) hosts=\(.orchestrator_hosts|length) catalog_managers=\(.catalog_managers|length) jobs=\(.jobs|length)"' "$src"); secrets under test: $(wc -l <"$sd/all" | tr -d ' ')"

  # a clean orchestrator database, then the legacy file next to it, then boot
  stop_node orch
  if [ "$ENGINE" = sqlite ]; then rm -f "$QA_TMP/$ENGINE-orch.db" "$QA_TMP/$ENGINE-orch.db-wal" "$QA_TMP/$ENGINE-orch.db-shm"
  else pg_admin "drop database if exists qa_orch with (force)"; pg_admin "create database qa_orch"; fi
  rm -f "$dir/data.json"; cp "$src" "$dir/data.json"; chmod 600 "$dir/data.json"
  ENC_KEY_CUR=$ENC_KEY_A
  if ! start_node orch; then ck "orchestrator boots on the legacy store" 'false'; case_end; return; fi
  TOK=$(tok "$ORCH" root "$ROOT_PW")

  # A VM listed under two hosts in the old file becomes one row (a VM id is unique), which the importer's own
  # validation reports as a VirtualMachines count mismatch. That is the only difference accepted here, and only
  # when the numbers are exactly the duplicates in the file.
  local vm_all vm_uniq
  vm_all=$(jq '[.orchestrator_hosts[].virtual_machines[]?|.ID]|length' "$src"); vm_uniq=$(jq '[.orchestrator_hosts[].virtual_machines[]?|.ID]|unique|length' "$src")
  ck "legacy import ran and validated every collection" 'grep -q "legacy migration validation finished" "$QA_TMP/$ENGINE-orch.log"'
  ck "no rollback, and no count mismatch other than VMs listed under two hosts" '! grep -q "legacy migration rolled back" "$QA_TMP/$ENGINE-orch.log" && [ -z "$(grep "validation MISMATCH" "$QA_TMP/$ENGINE-orch.log" | grep -v "VirtualMachines: legacy=$vm_all new=$vm_uniq")" ]'
  warn "no VM id is listed under two hosts in the file ($((vm_all - vm_uniq)) collapsed into one row: check they are the same VM)" '[ "$vm_all" = "$vm_uniq" ]'
  ck "completion marker written once" '[ "$(db_count orch legacy_migration_marker)" = 1 ]'
  ck "the legacy file was not modified" '[ "$(cksum <"$src")" = "$(cksum <"$dir/data.json")" ]'

  exp=$(jq '.users|length' "$src"); n=$(db_count orch users)
  ck "every legacy user is present ($n rows for $exp legacy users)" '[ "$n" -ge "$exp" ] && [ -z "$(for u in $(jq -r ".users[].username" "$src"); do [ "$(db_count orch users "username='"'"'$u'"'"'")" = 1 ] || echo missing; done)" ]'
  ck "password hashes carried over byte for byte (non-root users)" '[ -z "$(jq -r ".users[]|select(.username!=\"root\")|[.username,.password]|@tsv" "$src" | while IFS="	" read -r u h; do [ "$(dbq orch "select password from users where username='"'"'$u'"'"'")" = "$h" ] || echo bad; done)" ]'
  exp=$(jq '.api_keys|length' "$src"); n=$(db_count orch api_keys)
  ck "every API key imported with its hashed secret ($n/$exp)" '[ "$n" = "$exp" ] && [ -z "$(jq -r ".api_keys[]|[.id,.secret]|@tsv" "$src" | while IFS="	" read -r a b; do [ "$(dbq orch "select secret from api_keys where id='"'"'$a'"'"'")" = "$b" ] || echo bad; done)" ]'
  exp=$(jq '.orchestrator_hosts|length' "$src"); n=$(db_count orch orchestrator_hosts)
  ck "every orchestrator host imported ($n/$exp)" '[ "$n" = "$exp" ]'
  exp=$(jq '[.orchestrator_hosts[].virtual_machines[]?|.ID]|unique|length' "$src"); n=$(db_count orch virtual_machines)
  ck "virtual machines imported ($n rows, $exp distinct in the file)" '[ "$n" -ge "$exp" ]'
  exp=$(jq '.jobs|length' "$src"); n=$(db_count orch jobs)
  ck "jobs imported ($n/$exp)" '[ "$n" -ge "$exp" ]'
  ck "every catalog manager name is present" '[ -z "$(jq -r ".catalog_managers[].name" "$src" | while read -r a; do [ "$(db_count orch catalog_managers "name='"'"'$a'"'"'")" -ge 1 ] || echo missing; done)" ]'

  # the credentials: nothing from the old store may stay in clear on the FIRST start after the import
  [ -s "$sd/cm" ]   && ck "catalog manager credentials are not in clear text after the first start" '! dbdump orch | grep -qF -f "$sd/cm"'
  [ -s "$sd/host" ] && ck "host credentials are not in clear text after the first start" '! dbdump orch | grep -qF -f "$sd/host"'
  [ -s "$sd/tls" ]  && ck "reverse proxy TLS keys are not in clear text after the first start" '! dbdump orch | grep -qF -f "$sd/tls"'
  [ -s "$sd/prov" ] && ck "catalog provider secrets are not in clear text after the first start" '! dbq orch "select provider from catalog_manifests" | grep -qF -f "$sd/prov"'
  [ -s "$sd/all" ]  && ck "none of those secrets reached the node log" '! grep -qF -f "$sd/all" "$QA_TMP/$ENGINE-orch.log"'
  [ -s "$sd/host" ] && ck "host credentials carry the sealed envelope" '[ "$(db_count orch orchestrator_hosts "authentication like '"'"'%enc:v1:%'"'"'")" -ge 1 ]'
  [ -s "$sd/cm" ]   && ck "catalog manager password is stored as ciphertext" '[ "$(db_count orch catalog_managers "password<>'"'"''"'"' and password not like '"'"'%enc:v1:%'"'"' and length(password)>=256")" -ge 1 ] || [ "$(dbq orch "select max(length(password)) from catalog_managers")" -ge 256 ]'

  # what the running service can do with the imported data
  if [ -n "$TOK" ]; then
    c=$(req GET "$ORCH/v1/orchestrator/hosts" "$TOK")
    ck "host list answers 200 (got $c) and carries no stored secret" '[ "$c" = 200 ] && ! grep -qF -f "$sd/all" "$QA_LAST"'
    c=$(req GET "$ORCH/v1/catalog-managers" "$TOK")
    ck "catalog manager list answers 200 (got $c) and carries no stored secret" '[ "$c" = 200 ] && ! grep -qF -f "$sd/all" "$QA_LAST"'
    c=$(req GET "$ORCH/v1/orchestrator/machines" "$TOK")
    note "machine list status is $c (its handler answers 202 Accepted although the API docs say 200)"
    ck "machine list succeeds (got $c)" 'is2xx "$c"'
    is2xx "$c" || note "machine list body: $(head -c 300 "$QA_LAST" | tr '\n' ' ')"
    note "machine list returned $(jq 'length' "$QA_LAST" 2>/dev/null || echo '?') VMs; the file has $vm_uniq (VMs of hosts the orchestrator cannot reach are not listed live)"
    c=$(req GET "$ORCH/v1/auth/users" "$TOK")
    ck "user list answers 200 (got $c) with no password or hash" '[ "$c" = 200 ] && ! grep -q "\$2[aby]\$" "$QA_LAST"'
  else
    note "root could not log in with the configured password (the legacy file's root keeps its old password); API checks skipped"
  fi

  # second start: imported once, nothing changes
  a=$(db_count orch users); b=$(db_count orch virtual_machines)
  restart_node orch || true
  ck "second start skips the import" 'grep -q "already migrated" "$QA_TMP/$ENGINE-orch.log"'
  ck "second start changes no row counts" '[ "$(db_count orch users)" = "$a" ] && [ "$(db_count orch virtual_machines)" = "$b" ] && [ "$(db_count orch legacy_migration_marker)" = 1 ]'
  [ -s "$sd/all" ] && ck "still no legacy secret in clear after the second start" '! dbdump orch | grep -qF -f "$sd/all"'
  rm -rf "$sd"
  case_end
}

# ================================================================ driver

run_engine() { # run_engine <engine> <cases...>
  local e=$1 c; shift
  qa_setup "$e" || { log "setup failed for $e"; qa_teardown; return 2; }
  trap 'qa_teardown' EXIT
  trap 'exit 130' INT TERM
  HOST_ID=""; REG_DONE=0; VM_ID=""
  for c in "$@"; do
    case " $SKIP " in *" $c "*) continue ;; esac
    if declare -F "case_$c" >/dev/null; then "case_$c"; else log "unknown case $c"; fi
  done
  printf '%s\n' "${QA_CHECKS[@]}" | sort >"$QA_TMP/checks-$e.txt"; QA_CHECKS=()
  qa_teardown; trap - EXIT INT TERM
}

main() {
  local engines="both" cases="" a
  while [ $# -gt 0 ]; do
    case $1 in
      --list) echo $ALL; return 0 ;;
      --engine) engines=$2; shift ;;
      *) cases="$cases $1" ;;
    esac; shift
  done
  [ -n "$cases" ] || cases=$ALL
  qa_reap_stale
  local rc=0 list
  case $engines in both) list="sqlite postgres" ;; sqlite|postgres) list=$engines ;; *) log "--engine must be sqlite, postgres or both"; return 2 ;; esac
  for a in $list; do run_engine "$a" $cases; [ $? = 2 ] && rc=2; done

  log ""; log "================ results ================"
  local fails=0 warns=0 r
  printf '| Engine | Case | Result | Notes |\n|---|---|---|---|\n' | tee "$QA_TMP/report.md"
  for r in "${QA_RESULTS[@]}"; do
    IFS='|' read -r e c s m <<<"$r"
    printf '| %s | %s | %s | %s |\n' "$e" "$c" "$s" "$m" | tee -a "$QA_TMP/report.md"
    [ "$s" = FAIL ] && fails=$((fails + 1)); [ "$s" = WARN ] && warns=$((warns + 1))
  done
  if [ "$engines" = both ] && [ -s "$QA_TMP/checks-sqlite.txt" ] && [ -s "$QA_TMP/checks-postgres.txt" ]; then
    log ""; log "---------------- engine parity (same check, different outcome) ----------------"
    # Same check, same outcome. Cases that exist for one engine only (E7: where a host-only node gets its key;
    # M1, S1 and Z1's database-password check: postgres / sqlite specifics) are checked on their own engine and left out of the comparison, and
    # wording that merely names the engine or a measured duration is normalised so it cannot look like a difference.
    qa_norm() { grep -vE '^(E7|M1|S1)\||database password is absent' "$1" | sed -E 's/(sqlite|postgres)/ENGINE/g; s/[0-9]+s\)/Ns)/g; s/took [0-9]+s/took Ns/g; s/waited [0-9]+s/waited Ns/g' | sort; }
    qa_norm "$QA_TMP/checks-sqlite.txt" >"$QA_TMP/parity-sqlite.txt"; qa_norm "$QA_TMP/checks-postgres.txt" >"$QA_TMP/parity-postgres.txt"
    local d; d=$(diff "$QA_TMP/parity-sqlite.txt" "$QA_TMP/parity-postgres.txt" | grep '^[<>]' | sed 's/^< /sqlite   : /; s/^> /postgres : /')
    if [ -n "$d" ]; then echo "$d" >&2; fails=$((fails + 1)); else log "identical on both engines"; fi
  fi
  log ""; log "FAIL: $fails   WARN: $warns   report: $QA_TMP/report.md   logs: $QA_TMP"
  [ "$rc" = 2 ] && return 2
  [ "$fails" = 0 ]
}

main "$@"
