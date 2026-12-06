const MAX_VERSIONS = 15;
const MAX_BODY_BYTES = 2 * 1024 * 1024; // 2 MB
const MAX_AUTH_FAILURES = 5;
const MAX_INVITES = 200;
const RATE_LIMIT_TTL_SEC = 600; // 10 minutes
const USER_RE = /^[a-z0-9_-]{3,32}$/;
const PROFILE_RE = /^[a-zA-Z0-9_-]{1,48}$/;
const SNAP_ID_RE = /^[a-zA-Z0-9_-]{4,64}$/;
const INVITE_CODE_RE = /^[A-Za-z0-9_-]{4,48}$/;
const HEX64_RE = /^[a-fA-F0-9]{64}$/;

const INVITES_KEY = "admin:invites";
const USERS_INDEX_KEY = "admin:users";

function jsonResp(data, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
    },
  });
}

function errResp(status, msg) {
  return jsonResp({ ok: false, error: msg }, status);
}

async function sha256Hex(text) {
  const buf = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  return Array.from(new Uint8Array(buf), (b) => b.toString(16).padStart(2, "0")).join("");
}

async function constantTimeEqual(a, b) {
  if (typeof a !== "string" || typeof b !== "string") return false;
  const ha = await sha256Hex(a);
  const hb = await sha256Hex(b);
  let diff = 0;
  for (let i = 0; i < ha.length; i++) diff |= ha.charCodeAt(i) ^ hb.charCodeAt(i);
  return diff === 0 && a.length === b.length;
}

function randomHex(bytes) {
  const arr = new Uint8Array(bytes);
  crypto.getRandomValues(arr);
  return Array.from(arr, (b) => b.toString(16).padStart(2, "0")).join("");
}

function generateInviteCode() {
  const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"; // omit 0/O/1/I
  const rnd = new Uint8Array(8);
  crypto.getRandomValues(rnd);
  const chars = Array.from(rnd, (b) => alphabet[b % alphabet.length]).join("");
  return `S8-${chars.slice(0, 4)}-${chars.slice(4, 8)}`;
}

function normalizeUser(raw) {
  const u = String(raw || "").trim().toLowerCase();
  return USER_RE.test(u) ? u : null;
}

function parseProfile(url) {
  const raw = (url.searchParams.get("profile") || "s8-main").trim();
  return PROFILE_RE.test(raw) ? raw : null;
}

function clientIP(request) {
  return (request.headers.get("CF-Connecting-IP") || "unknown").slice(0, 64);
}

function userKey(user) {
  return `user:${user}`;
}
function profilesIndexKey(user) {
  return `u:${user}:profiles`;
}
function indexKey(user, profile) {
  return `u:${user}:p:${profile}:index`;
}
function snapKey(user, profile, id) {
  return `u:${user}:p:${profile}:snap:${id}`;
}
function rlKey(scope, id) {
  return `rl:${scope}:${id}`;
}

function isAdminUser(username, record, env) {
  if (record && record.role === "admin") return true;
  const envAdmins = String(env.ADMIN_USERS || "")
    .split(",")
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean);
  return envAdmins.includes(String(username || "").toLowerCase());
}

async function checkRateLimit(env, scope, id) {
  const val = await env.S8_SYNC_KV.get(rlKey(scope, id));
  const count = Number(val || "0");
  return count >= MAX_AUTH_FAILURES;
}

async function recordFailure(env, scope, id) {
  const key = rlKey(scope, id);
  const val = await env.S8_SYNC_KV.get(key);
  const next = Number(val || "0") + 1;
  await env.S8_SYNC_KV.put(key, String(next), { expirationTtl: RATE_LIMIT_TTL_SEC });
  return next;
}

async function clearFailure(env, scope, id) {
  await env.S8_SYNC_KV.delete(rlKey(scope, id));
}

async function readInvites(env) {
  const raw = await env.S8_SYNC_KV.get(INVITES_KEY, "json");
  return Array.isArray(raw) ? raw : [];
}

async function saveInvites(env, list) {
  await env.S8_SYNC_KV.put(INVITES_KEY, JSON.stringify(list));
}

async function readUsersIndex(env) {
  const raw = await env.S8_SYNC_KV.get(USERS_INDEX_KEY, "json");
  return raw && typeof raw === "object" && !Array.isArray(raw) ? raw : {};
}

async function upsertUserIndex(env, user, info) {
  const idx = await readUsersIndex(env);
  idx[user] = { ...(idx[user] || {}), ...info, username: user };
  await env.S8_SYNC_KV.put(USERS_INDEX_KEY, JSON.stringify(idx));
}

async function verifyUserCredentials(request, env, user, authHash) {
  if (!user) return { ok: false, status: 400, error: "账号格式无效（需 3-32 位小写字母、数字、下划线或连字符）" };
  if (!HEX64_RE.test(String(authHash || ""))) return { ok: false, status: 400, error: "无效的认证凭证格式" };

  const ip = clientIP(request);
  const rlId = `${user}:${ip}`;
  if (await checkRateLimit(env, "auth", rlId)) {
    return { ok: false, status: 429, error: "连续认证失败次数过多，请 10 分钟后再试" };
  }

  const rec = await env.S8_SYNC_KV.get(userKey(user), "json");
  if (!rec || !rec.salt || !rec.verifier) {
    await recordFailure(env, "auth", rlId);
    return { ok: false, status: 401, error: "账号或密码错误" };
  }

  const expected = await sha256Hex(`${rec.salt}:${authHash.toLowerCase()}`);
  if (!(await constantTimeEqual(expected, rec.verifier))) {
    await recordFailure(env, "auth", rlId);
    return { ok: false, status: 401, error: "账号或密码错误" };
  }

  await clearFailure(env, "auth", rlId);
  const admin = isAdminUser(user, rec, env);
  return { ok: true, user, record: rec, isAdmin: admin };
}

async function authorizeRequest(request, env) {
  const user = normalizeUser(request.headers.get("X-Sync-User"));
  const authHash = (request.headers.get("X-Sync-Auth") || "").trim();
  if (!user || !authHash) {
    return { ok: false, status: 401, error: "未登录：缺少账号认证头" };
  }
  return verifyUserCredentials(request, env, user, authHash);
}

async function readIndex(env, user, profile) {
  const raw = await env.S8_SYNC_KV.get(indexKey(user, profile), "json");
  return Array.isArray(raw) ? raw : [];
}

async function readProfilesIndex(env, user) {
  const raw = await env.S8_SYNC_KV.get(profilesIndexKey(user), "json");
  return raw && typeof raw === "object" && !Array.isArray(raw) ? raw : {};
}

async function syncProfilesIndex(env, user, profile, list) {
  const profiles = await readProfilesIndex(env, user);
  if (!list || list.length === 0) {
    delete profiles[profile];
  } else {
    const latest = list[0];
    profiles[profile] = {
      profile,
      count: list.length,
      updated_at: latest.created_at || new Date().toISOString(),
      latest_id: latest.id,
      latest_note: latest.note || "",
      latest_sha256: latest.sha256 || "",
      summary: latest.summary || {},
    };
  }
  await env.S8_SYNC_KV.put(profilesIndexKey(user), JSON.stringify(profiles));
  await upsertUserIndex(env, user, {
    device_count: Object.keys(profiles).length,
    last_active_at: new Date().toISOString(),
  });
}

function makeSnapshotId() {
  const now = new Date();
  const pad = (n, w = 2) => String(n).padStart(w, "0");
  const ts =
    now.getUTCFullYear() +
    pad(now.getUTCMonth() + 1) +
    pad(now.getUTCDate()) +
    "-" +
    pad(now.getUTCHours()) +
    pad(now.getUTCMinutes()) +
    pad(now.getUTCSeconds());
  return `${ts}-${randomHex(4)}`;
}

async function readJSONBody(request, maxBytes = 64 * 1024) {
  const cl = Number(request.headers.get("Content-Length") || "0");
  if (cl > maxBytes) return { error: "payload too large", status: 413 };
  const text = await request.text();
  if (text.length > maxBytes) return { error: "payload too large", status: 413 };
  try {
    const obj = JSON.parse(text);
    if (!obj || typeof obj !== "object") return { error: "invalid json body", status: 400 };
    return { obj, text };
  } catch {
    return { error: "invalid json body", status: 400 };
  }
}

function inviteStatus(inv, nowMs) {
  if (!inv.enabled) return "disabled";
  if (inv.expires_at && Date.parse(inv.expires_at) < nowMs) return "expired";
  if (inv.max_uses > 0 && (inv.used_count || 0) >= inv.max_uses) return "exhausted";
  return "active";
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const path = url.pathname.replace(/\/+$/, "") || "/";

    // Public health check
    if (request.method === "GET" && (path === "/health" || path === "/")) {
      return jsonResp({
        ok: true,
        service: "s8-gateway-sync",
        version: 3,
        auth_mode: "account-password",
        invite_required: true,
        max_versions: MAX_VERSIONS,
      });
    }

    // POST /auth/register -> requires valid dynamic invite code (or bootstrap INVITE_CODE if no users exist yet)
    if (request.method === "POST" && path === "/auth/register") {
      const ip = clientIP(request);
      if (await checkRateLimit(env, "reg", ip)) {
        return errResp(429, "注册尝试次数过多，请 10 分钟后再试");
      }
      const { obj, error, status } = await readJSONBody(request);
      if (error) return errResp(status, error);

      const user = normalizeUser(obj.username);
      if (!user) return errResp(400, "账号需为 3-32 位小写字母、数字、下划线或连字符");
      const authHash = String(obj.auth_hash || "").trim().toLowerCase();
      if (!HEX64_RE.test(authHash)) return errResp(400, "无效的密码派生哈希");
      const gotInvite = String(obj.invite_code || "").trim();
      if (!gotInvite) return errResp(400, "请输入注册邀请码");

      const existing = await env.S8_SYNC_KV.get(userKey(user), "json");
      if (existing) {
        return errResp(409, `账号 "${user}" 已被注册，请直接登录或换一个账号名`);
      }

      const invites = await readInvites(env);
      const nowMs = Date.now();
      let matchedIdx = -1;
      for (let i = 0; i < invites.length; i++) {
        if (await constantTimeEqual(gotInvite.toUpperCase(), String(invites[i].code || "").toUpperCase())) {
          matchedIdx = i;
          break;
        }
      }

      let usedInviteLabel = "";
      let assignedRole = isAdminUser(user, null, env) ? "admin" : "user";

      if (matchedIdx >= 0) {
        const inv = invites[matchedIdx];
        const st = inviteStatus(inv, nowMs);
        if (st === "disabled") return errResp(403, "该邀请码已被管理员停用");
        if (st === "expired") return errResp(403, "该邀请码已过期");
        if (st === "exhausted") return errResp(403, "该邀请码使用次数已用完");
        usedInviteLabel = inv.code;
      } else {
        // Fallback to bootstrap env.INVITE_CODE ONLY if configured AND no dynamic invites exist yet
        const bootstrapCode = String(env.INVITE_CODE || "").trim();
        const usersIdx = await readUsersIndex(env);
        const allowBootstrap = bootstrapCode && invites.length === 0 && Object.keys(usersIdx).length === 0;
        if (allowBootstrap && (await constantTimeEqual(gotInvite, bootstrapCode))) {
          usedInviteLabel = "BOOTSTRAP";
          assignedRole = "admin";
        } else {
          await recordFailure(env, "reg", ip);
          return errResp(403, "注册邀请码无效，请联系管理员获取有效邀请码");
        }
      }

      const salt = randomHex(16);
      const verifier = await sha256Hex(`${salt}:${authHash}`);
      const now = new Date().toISOString();
      await env.S8_SYNC_KV.put(
        userKey(user),
        JSON.stringify({
          username: user,
          role: assignedRole,
          salt,
          verifier,
          invite_used: usedInviteLabel,
          created_at: now,
        })
      );

      if (matchedIdx >= 0) {
        const inv = invites[matchedIdx];
        inv.used_count = Number(inv.used_count || 0) + 1;
        inv.used_by = Array.isArray(inv.used_by) ? [...inv.used_by, user] : [user];
        inv.last_used_at = now;
        await saveInvites(env, invites);
      }

      await upsertUserIndex(env, user, {
        role: assignedRole,
        invite_used: usedInviteLabel,
        created_at: now,
        device_count: 0,
      });
      await clearFailure(env, "reg", ip);

      return jsonResp(
        {
          ok: true,
          username: user,
          role: assignedRole,
          is_admin: assignedRole === "admin",
          created_at: now,
        },
        201
      );
    }

    // POST /auth/login
    if (request.method === "POST" && path === "/auth/login") {
      const { obj, error, status } = await readJSONBody(request);
      if (error) return errResp(status, error);
      const user = normalizeUser(obj.username);
      const authHash = String(obj.auth_hash || "").trim();
      const v = await verifyUserCredentials(request, env, user, authHash);
      if (!v.ok) return errResp(v.status, v.error);

      const map = await readProfilesIndex(env, user);
      const profiles = Object.values(map).sort((a, b) =>
        String(b.updated_at || "").localeCompare(String(a.updated_at || ""))
      );
      return jsonResp({
        ok: true,
        username: user,
        role: v.isAdmin ? "admin" : "user",
        is_admin: v.isAdmin,
        profiles,
      });
    }

    // All remaining endpoints require X-Sync-User + X-Sync-Auth
    const auth = await authorizeRequest(request, env);
    if (!auth.ok) return errResp(auth.status, auth.error);
    const user = auth.user;

    // POST /auth/change-password
    if (request.method === "POST" && path === "/auth/change-password") {
      const { obj, error, status } = await readJSONBody(request);
      if (error) return errResp(status, error);
      const newHash = String(obj.new_auth_hash || "").trim().toLowerCase();
      if (!HEX64_RE.test(newHash)) return errResp(400, "无效的新密码派生哈希");

      const salt = randomHex(16);
      const verifier = await sha256Hex(`${salt}:${newHash}`);
      const updated = {
        ...auth.record,
        salt,
        verifier,
        updated_at: new Date().toISOString(),
      };
      await env.S8_SYNC_KV.put(userKey(user), JSON.stringify(updated));
      return jsonResp({ ok: true, username: user, is_admin: auth.isAdmin });
    }

    // ===== ADMIN ROUTES =====
    if (path.startsWith("/admin/")) {
      if (!auth.isAdmin) {
        return errResp(403, "权限不足：仅管理员可访问此接口");
      }

      // GET /admin/invites -> list all invite codes
      if (request.method === "GET" && path === "/admin/invites") {
        const list = await readInvites(env);
        const nowMs = Date.now();
        const enriched = list.map((inv) => ({ ...inv, status: inviteStatus(inv, nowMs) }));
        return jsonResp({ ok: true, invites: enriched });
      }

      // POST /admin/invites -> create new invite code
      if (request.method === "POST" && path === "/admin/invites") {
        const { obj, error, status } = await readJSONBody(request);
        if (error) return errResp(status, error);
        const list = await readInvites(env);
        if (list.length >= MAX_INVITES) {
          return errResp(400, `邀请码数量已达上限 (${MAX_INVITES})，请先清理无用邀请码`);
        }

        let code = String(obj.code || "").trim().toUpperCase();
        if (code === "") {
          code = generateInviteCode();
        } else if (!INVITE_CODE_RE.test(code)) {
          return errResp(400, "自定义邀请码需为 4-48 位字母、数字、下划线或连字符");
        }
        if (list.some((x) => String(x.code || "").toUpperCase() === code)) {
          return errResp(409, `邀请码 "${code}" 已存在`);
        }

        let maxUses = Number(obj.max_uses);
        if (!Number.isFinite(maxUses) || maxUses < 0) maxUses = 1;
        maxUses = Math.floor(maxUses);

        let expiresAt = "";
        const expHours = Number(obj.expires_hours || 0);
        if (Number.isFinite(expHours) && expHours > 0) {
          expiresAt = new Date(Date.now() + expHours * 3600 * 1000).toISOString();
        }

        const item = {
          code,
          note: String(obj.note || "").trim().slice(0, 120),
          max_uses: maxUses,
          used_count: 0,
          used_by: [],
          enabled: true,
          expires_at: expiresAt,
          created_at: new Date().toISOString(),
          created_by: user,
        };
        const nextList = [item, ...list];
        await saveInvites(env, nextList);
        return jsonResp({ ok: true, invite: { ...item, status: "active" } }, 201);
      }

      // PATCH / DELETE /admin/invites/:code
      if (path.startsWith("/admin/invites/")) {
        const targetCode = decodeURIComponent(path.slice("/admin/invites/".length)).trim().toUpperCase();
        if (!INVITE_CODE_RE.test(targetCode)) return errResp(400, "无效的邀请码格式");
        const list = await readInvites(env);
        const idx = list.findIndex((x) => String(x.code || "").toUpperCase() === targetCode);
        if (idx < 0) return errResp(404, "未找到该邀请码");

        if (request.method === "PATCH") {
          const { obj, error, status } = await readJSONBody(request);
          if (error) return errResp(status, error);
          if (typeof obj.enabled === "boolean") list[idx].enabled = obj.enabled;
          if (typeof obj.note === "string") list[idx].note = obj.note.trim().slice(0, 120);
          if (obj.max_uses !== undefined) {
            const mu = Math.floor(Number(obj.max_uses));
            if (Number.isFinite(mu) && mu >= 0) list[idx].max_uses = mu;
          }
          await saveInvites(env, list);
          return jsonResp({
            ok: true,
            invite: { ...list[idx], status: inviteStatus(list[idx], Date.now()) },
          });
        }

        if (request.method === "DELETE") {
          const nextList = list.filter((_, i) => i !== idx);
          await saveInvites(env, nextList);
          return jsonResp({ ok: true, deleted: targetCode, remaining: nextList.length });
        }
      }

      // GET /admin/users -> list registered accounts metadata (no secrets/data)
      if (request.method === "GET" && path === "/admin/users") {
        const idx = await readUsersIndex(env);
        const list = Object.values(idx)
          .map((u) => ({
            username: u.username,
            role: isAdminUser(u.username, u, env) ? "admin" : "user",
            invite_used: u.invite_used || "",
            created_at: u.created_at || "",
            last_active_at: u.last_active_at || "",
            device_count: Number(u.device_count || 0),
          }))
          .sort((a, b) => String(b.created_at || "").localeCompare(String(a.created_at || "")));
        return jsonResp({ ok: true, users: list });
      }

      return errResp(404, "admin endpoint not found");
    }

    // ===== USER SNAPSHOT ROUTES =====
    if (request.method === "GET" && path === "/profiles") {
      const map = await readProfilesIndex(env, user);
      const list = Object.values(map).sort((a, b) =>
        String(b.updated_at || "").localeCompare(String(a.updated_at || ""))
      );
      return jsonResp({ ok: true, username: user, is_admin: auth.isAdmin, profiles: list });
    }

    if (request.method === "GET" && path === "/snapshots") {
      const profile = parseProfile(url);
      if (!profile) return errResp(400, "设备名称无效（需 1-48 位字母、数字、下划线或连字符）");
      const list = await readIndex(env, user, profile);
      return jsonResp({
        ok: true,
        username: user,
        is_admin: auth.isAdmin,
        profile,
        max_versions: MAX_VERSIONS,
        snapshots: list,
      });
    }

    if (request.method === "PUT" && path === "/snapshots") {
      const profile = parseProfile(url);
      if (!profile) return errResp(400, "设备名称无效（需 1-48 位字母、数字、下划线或连字符）");
      const { obj: payload, text: bodyText, error, status } = await readJSONBody(request, MAX_BODY_BYTES);
      if (error) return errResp(status, error);

      if (typeof payload.ciphertext !== "string" || !payload.ciphertext) {
        return errResp(400, "missing encrypted ciphertext");
      }
      if (typeof payload.salt !== "string" || typeof payload.nonce !== "string") {
        return errResp(400, "missing encryption salt/nonce");
      }
      const sha256 = String(payload.sha256 || "").trim();
      if (!HEX64_RE.test(sha256)) return errResp(400, "invalid sha256");

      const list = await readIndex(env, user, profile);
      const force = Boolean(payload.force);
      if (!force && list.length > 0 && list[0].sha256 === sha256) {
        return jsonResp({
          ok: true,
          skipped: true,
          reason: "unchanged",
          username: user,
          profile,
          snapshot: list[0],
        });
      }

      const id = makeSnapshotId();
      const createdAt = payload.created_at || new Date().toISOString();
      const note = String(payload.note || "").slice(0, 200);
      const summary = payload.summary && typeof payload.summary === "object" ? payload.summary : {};

      const meta = {
        id,
        username: user,
        profile,
        created_at: createdAt,
        note,
        auto: Boolean(payload.auto),
        sha256,
        size: bodyText.length,
        schema_version: Number(payload.schema_version || 1),
        panel_version: String(payload.panel_version || ""),
        summary,
      };

      const record = {
        ...meta,
        cipher: String(payload.cipher || "aes-256-gcm"),
        kdf: String(payload.kdf || "pbkdf2-sha256"),
        iterations: Number(payload.iterations || 120000),
        salt: payload.salt,
        nonce: payload.nonce,
        ciphertext: payload.ciphertext,
      };

      await env.S8_SYNC_KV.put(snapKey(user, profile, id), JSON.stringify(record));

      const nextList = [meta, ...list];
      const evicted = nextList.slice(MAX_VERSIONS);
      const kept = nextList.slice(0, MAX_VERSIONS);
      await env.S8_SYNC_KV.put(indexKey(user, profile), JSON.stringify(kept));
      await syncProfilesIndex(env, user, profile, kept);

      for (const old of evicted) {
        if (old && old.id) {
          await env.S8_SYNC_KV.delete(snapKey(user, profile, old.id));
        }
      }

      return jsonResp({
        ok: true,
        skipped: false,
        username: user,
        profile,
        snapshot: meta,
        total: kept.length,
      });
    }

    if (path.startsWith("/snapshots/")) {
      const profile = parseProfile(url);
      if (!profile) return errResp(400, "设备名称无效（需 1-48 位字母、数字、下划线或连字符）");
      const rawId = decodeURIComponent(path.slice("/snapshots/".length));

      if (request.method === "GET") {
        let targetId = rawId;
        if (targetId === "latest") {
          const list = await readIndex(env, user, profile);
          if (list.length === 0) return errResp(404, `设备 "${profile}" 暂无云端备份`);
          targetId = list[0].id;
        }
        if (!SNAP_ID_RE.test(targetId)) return errResp(400, "invalid snapshot id");
        const snap = await env.S8_SYNC_KV.get(snapKey(user, profile, targetId), "json");
        if (!snap) return errResp(404, "snapshot not found");
        return jsonResp({ ok: true, username: user, profile, snapshot: snap });
      }

      if (request.method === "DELETE") {
        if (!SNAP_ID_RE.test(rawId)) return errResp(400, "invalid snapshot id");
        const list = await readIndex(env, user, profile);
        const kept = list.filter((item) => item && item.id !== rawId);
        await env.S8_SYNC_KV.delete(snapKey(user, profile, rawId));
        if (kept.length === 0) {
          await env.S8_SYNC_KV.delete(indexKey(user, profile));
        } else {
          await env.S8_SYNC_KV.put(indexKey(user, profile), JSON.stringify(kept));
        }
        await syncProfilesIndex(env, user, profile, kept);
        return jsonResp({ ok: true, deleted: rawId, username: user, profile, remaining: kept.length });
      }
    }

    return errResp(404, "not found");
  },
};
