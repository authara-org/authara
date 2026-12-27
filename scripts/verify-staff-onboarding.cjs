/* Run against a fresh disposable instance. The deployment setup key comes from the environment. */
const assert = require("node:assert/strict");
const { randomBytes } = require("node:crypto");
const { setTimeout: delay } = require("node:timers/promises");

const base = new URL(process.env.AUTHARA_VERIFY_URL);
const mail = new URL(process.env.AUTHARA_VERIFY_MAILPIT_URL);
const setupKey = process.env.AUTHARA_SETUP_KEY;
const hostedUI = process.env.AUTHARA_VERIFY_HOSTED_UI !== "false";
const verifyEmail = process.env.AUTHARA_VERIFY_EMAIL === "true";
const { chromium } = require("playwright");

for (const endpoint of [base, mail]) {
  if (!["localhost", "127.0.0.1", "[::1]"].includes(endpoint.hostname)) {
    throw new Error("Run this suite against loopback test fixtures.");
  }
}
assert.ok(setupKey, "Set the disposable instance's setup key.");

const suffix = randomBytes(5).toString("hex");
const owners = [`owner-${suffix}@example.test`, `contender-${suffix}@example.test`];
const customer = `customer-${suffix}@example.test`;
const staff = `staff-${suffix}@example.test`;
const revoked = `revoked-${suffix}@example.test`;
const api = new URL("/auth/api/v1/", base);
const password = randomBytes(24).toString("base64url");
let step = "start Chromium";

async function latestMail(address, predicate, excluded = "") {
  const expiry = Date.now() + 60_000;
  while (Date.now() < expiry) {
    const search = new URL("/api/v1/search", mail);
    search.searchParams.set("query", `to:${address}`);
    const result = await (await fetch(search)).json();
    for (const message of result.messages || []) {
      if (message.ID === excluded) continue;
      const detail = await (
        await fetch(new URL(`/api/v1/message/${message.ID}`, mail))
      ).json();
      if (predicate(detail)) return detail;
    }
    await delay(500);
  }
  throw new Error("Timed out waiting for fixture mail.");
}

function invitationLink(message) {
  const link = (message.Text || "").match(
    /https?:\/\/[^\s]+\/auth\/staff\/accept#[A-Za-z0-9_-]{43}/,
  );
  return link?.[0];
}

async function signIn(page, target, email) {
  await page.goto(new URL(`/auth/login?return_to=${encodeURIComponent(target)}`, base).href);
  await page.locator("#email").fill(email);
  await page.locator("#current-password").fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

async function codeFromMail(address) {
  const message = await latestMail(address, (value) => /\b\d{6}\b/.test(value.Text || ""));
  return message.Text.match(/\b\d{6}\b/)[0];
}

async function tokenLogin(request, email, audience, secret = password) {
  return request.post(new URL(`login?audience=${audience}&session_transport=token`, api).href, {
    data: { identifier: email, password: secret },
  });
}

async function registerCustomer(guest) {
  assert.equal((await guest.request.get(new URL("csrf", api).href)).status(), 200);
  const cookies = await guest.cookies(base.href);
  const csrf = cookies.find(({ name }) => name === "authara_csrf");
  assert.ok(csrf);
  const headers = { "X-CSRF-Token": csrf.value };
  const challenge = await guest.request.post(new URL("signup/challenges?audience=app", api).href, {
    headers,
    data: { email: customer, password },
  });
  assert.equal(challenge.status(), 202);
  const { challenge_id } = await challenge.json();
  const code = await codeFromMail(customer);
  const created = await guest.request.post(new URL("signup/challenges/verify?audience=app", api).href, {
    headers,
    data: { challenge_id, code },
  });
  assert.equal(created.status(), 201);
  const session = await created.json();
  assert.equal(session.user.account_kind, "standard");
  return session.user.id;
}

async function sendInvitation(admin, address) {
  await admin.locator("#staff-email").fill(address);
  await admin.getByRole("button", { name: "Invite staff", exact: true }).click();
  const row = admin.getByRole("row").filter({ hasText: address });
  await row.waitFor();
  return row;
}

async function run() {
  const browser = await chromium.launch({ channel: process.env.AUTHARA_VERIFY_BROWSER || undefined });
  try {
    const adminContext = await browser.newContext({ viewport: { width: 390, height: 844 } });
    const admin = await adminContext.newPage();
    const guest = await browser.newContext();
    const invitee = await guest.newPage();

    step = "browser setup and concurrent submission";
    await admin.goto(new URL("/auth/operator", base).href);
    assert.equal(new URL(admin.url()).pathname, "/auth/setup");
    await admin.getByRole("button", { name: "Create owner account" }).waitFor();
    await admin.locator("#setup-key").fill(setupKey);
    await admin.locator("#setup-email").fill(owners[0]);
    await admin.locator("#setup-password").fill(password);
    const setupReplica = new URL(process.env.AUTHARA_VERIFY_REPLICA_URL || base);
    assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(setupReplica.hostname));
    await invitee.goto(new URL("/auth/setup", setupReplica).href);
    const csrf = await invitee.locator("input[name=csrf_token]").inputValue();
    const [contender] = await Promise.all([
      guest.request.post(new URL("/auth/setup", setupReplica).href, {
        form: { csrf_token: csrf, setup_key: setupKey, email: owners[1], password },
        maxRedirects: 0,
      }),
      admin.getByRole("button", { name: "Create owner account" }).click(),
    ]);
    assert.equal(contender.status(), 303);
    await admin.getByRole("heading", { name: "Owner setup is closed" }).waitFor();
    await invitee.goto(new URL("/auth/setup", base).href);
    await invitee.getByRole("heading", { name: "Owner setup is closed" }).waitFor();
    assert.equal(await invitee.locator("#setup-key").count(), 0);

    const ownerLogin = await Promise.all(owners.map((email) => tokenLogin(guest.request, email, "admin")));
    assert.equal(ownerLogin.filter((result) => result.status() === 200).length, 1);
    const owner = owners[ownerLogin.findIndex((result) => result.status() === 200)];

    step = "native admin and required mailbox verification";
    await signIn(admin, "/auth/admin", owner);
    if (verifyEmail) {
      await admin.getByRole("button", { name: "Send verification code" }).click();
      await admin.locator("#verification-code").fill(await codeFromMail(owner));
      await admin.getByRole("button", { name: "Verify and continue" }).click();
    }
    await admin.getByRole("link", { name: "Staff", exact: true }).waitFor();
    await admin.goto(new URL("/auth/operator", base).href);
    await admin.getByRole("heading", { name: "Operator", exact: true }).waitFor();
    await admin.goto(new URL("/auth/admin/staff", base).href);

    step = "customer account and Staff administration CSRF";
    const customerID = await registerCustomer(guest);
    const invalidInvite = await adminContext.request.post(new URL("/auth/admin/staff", base).href, {
      form: { email: staff },
      maxRedirects: 0,
    });
    assert.equal(invalidInvite.status(), 403);

    step = "staff invitation reissue and explicit verified acceptance";
    const row = await sendInvitation(admin, staff);
    const first = await latestMail(staff, invitationLink);
    const firstURL = invitationLink(first);
    await invitee.goto(firstURL);
    await invitee.getByRole("button", { name: "Accept staff invitation" }).waitFor();
    await row.getByRole("button", { name: "Reissue" }).click();
    const replacement = await latestMail(staff, invitationLink, first.ID);
    await invitee.goto(firstURL);
    await invitee.getByRole("heading", { name: "Request a new invitation" }).waitFor();
    await invitee.goto(invitationLink(replacement));
    await invitee.locator("#staff-password").fill(password);
    await invitee.getByRole("button", { name: "Accept staff invitation" }).click();
    await invitee.getByRole("heading", { name: "Account ready" }).waitFor();
    const browserIdentity = await guest.request.get(new URL("user", api).href);
    assert.equal(browserIdentity.status(), 200);
    assert.equal((await browserIdentity.json()).id, customerID);
    await admin.goto(new URL("/auth/admin/staff", base).href);
    await admin.getByRole("row").filter({ hasText: staff }).getByRole("link", { name: "Open user" }).waitFor();
    await invitee.goto(invitationLink(replacement));
    await invitee.getByRole("heading", { name: "Request a new invitation" }).waitFor();

    step = "revoked invitation";
    const revokedRow = await sendInvitation(admin, revoked);
    const revokedMail = await latestMail(revoked, invitationLink);
    await revokedRow.getByRole("button", { name: "Revoke" }).click();
    await revokedRow.getByText("Revoked", { exact: true }).waitFor();
    await invitee.goto(invitationLink(revokedMail));
    await invitee.getByRole("heading", { name: "Request a new invitation" }).waitFor();

    step = "staff app audience, refresh and verified current user";
    const signedIn = await tokenLogin(guest.request, staff, "app");
    assert.equal(signedIn.status(), 200);
    const credentials = await signedIn.json();
    assert.equal(credentials.user.account_kind, "staff");
    assert.equal(credentials.user.email_verified, true);
    assert.deepEqual(credentials.organization_state, {
      status: "not_applicable",
      can_accept_invitation: false,
      can_create_organization: false,
    });
    const refresh = (audience) => guest.request.post(new URL("tokens/refresh", api).href, {
      data: { refresh_token: credentials.refresh_token, audience },
    });
    for (const audience of ["admin", "operator"]) {
      assert.equal((await refresh(audience)).status(), 403);
    }
    const refreshed = await refresh("app");
    assert.equal(refreshed.status(), 200);
    const tokens = await refreshed.json();
    const headers = { Authorization: `Bearer ${tokens.access_token}` };
    const user = await guest.request.get(new URL("user", api).href, { headers });
    assert.equal(user.status(), 200);
    const current = await user.json();
    assert.equal(current.account_kind, "staff");
    assert.equal(current.organization, undefined);
    assert.equal((await guest.request.get(new URL("organizations/current", api).href, { headers })).status(), 401);

    step = "customer UI routing and native staff recovery";
    const reset = await invitee.goto(new URL("/auth/password-reset?return_to=%2Fauth%2Fstaff%2Faccept%3Fready%3D1", base).href);
    assert.equal(reset.status(), 200);
    const newPassword = randomBytes(24).toString("base64url");
    await invitee.locator("#email").fill(staff);
    await invitee.locator("#new-password").fill(newPassword);
    await invitee.getByRole("button", { name: "Send reset code" }).click();
    const code = await codeFromMail(staff);
    for (let index = 0; index < code.length; index++) {
      await invitee.locator(`#code-${index}`).fill(code[index]);
    }
    await invitee.getByRole("button", { name: "Confirm", exact: true }).click();
    await invitee.waitForURL(/\/auth\/(staff\/accept|login)/);
    assert.equal((await guest.request.get(new URL("user", api).href, { headers })).status(), 401);
    assert.equal((await tokenLogin(guest.request, staff, "app", newPassword)).status(), 200);
    const customerPage = await invitee.goto(new URL("/auth/signup", base).href);
    assert.equal(customerPage.status(), hostedUI ? 200 : 404);

    console.log("Passed browser setup, Authara consoles, Staff invitation lifecycle, app refresh and audience, and customer UI routing.");
  } finally {
    await browser.close();
  }
}

run().catch((error) => {
  // Browser errors can contain form values or proof URLs. Emit only the phase and source location.
  const source = error.stack?.split("\n").find((line) => /verify-staff-onboarding\.cjs:\d+/.test(line));
  console.error(`Staff browser verification failed during ${step}.`, source?.trim() || "");
  process.exitCode = 1;
});
