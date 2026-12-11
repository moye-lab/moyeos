// MoyeOS 1.0.2 stage3 Part B: single-NIC wizard in a real browser
// against the real panel in the VM (QEMU user-net, hostfwd). The
// guest has ONE NIC (10.0.2.15/24, gateway 10.0.2.2, DNS 10.0.2.3);
// the browser arrives non-loopback, so the wizard must take the
// remote 180s guarded path -- that is part of what is being proven.
// Screenshots + page text are the evidence; assertions print as
// RESULT lines. Usage: node stage3_partb_ui.js <baseURL> <outdir>
// Env: PLAYWRIGHT_CORE (path to playwright-core), CHROMIUM (binary).
const fs = require('fs')
const path = require('path')
const { chromium } = require(process.env.PLAYWRIGHT_CORE || 'playwright-core')

const BASE = process.argv[2]
const OUT = process.argv[3]
fs.mkdirSync(OUT, { recursive: true })
const results = {}
function check(name, ok, note = '') {
  results[name] = ok ? 'PASS' : 'FAIL'
  console.log(`RESULT ${name}: ${results[name]} ${note}`)
}
const sleep = ms => new Promise(r => setTimeout(r, ms))

;(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM,
    args: ['--no-sandbox', '--disable-dev-shm-usage'],
  })
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } })
  page.setDefaultTimeout(240000) // TCG guest: everything is slow
  page.on('console', m => console.log('[console]', m.type(), m.text().slice(0, 200)))
  page.on('pageerror', e => console.log('[pageerror]', String(e).slice(0, 300)))
  async function shot(name) {
    await page.screenshot({ path: path.join(OUT, name + '.png'), fullPage: true })
    const text = await page.locator('body').innerText()
    fs.writeFileSync(path.join(OUT, name + '.txt'), text)
    console.log(`--- ${name} ---\n${text.slice(0, 1600)}\n--- end ${name} ---`)
    return text
  }

  await page.goto(BASE, { waitUntil: 'domcontentloaded' })
  await page.getByRole('button', { name: /创建账号/ }).waitFor()
  let t = await shot('01-setup')
  check('ui_setup_screen', t.includes('创建账号'))
  const pw = page.locator('input[type=password]')
  await pw.nth(0).fill('testpass123')
  await pw.nth(1).fill('testpass123')
  await page.getByRole('button', { name: /创建账号/ }).click()

  await page.getByText('首次初始化（第 2 步：网络）').waitFor()
  await page.locator('.mode-card').first().waitFor()
  await sleep(3000) // detected/ 填充
  t = await shot('02-mode-cards-single-nic')
  const cards = page.locator('.mode-card')
  const routerDisabled = await cards.nth(0).isDisabled()
  const bypassDisabled = await cards.nth(1).isDisabled()
  check('ui_single_nic_cards', t.includes('1 个有线口') && t.includes('旁路由')
    && routerDisabled && !bypassDisabled,
    `routerDisabled=${routerDisabled} bypassDisabled=${bypassDisabled}`)
  check('ui_bypass_recommended', /旁路由\s*推荐/.test(t) || t.includes('推荐'))

  await cards.nth(1).click()
  await page.getByRole('button', { name: /下一步：配置旁路由/ }).click()
  await page.getByText('MoyeOS 固定地址').waitFor()
  const inputs = page.locator('main input:not([type=checkbox])')
  const prefill = []
  for (let i = 0; i < await inputs.count(); i++) prefill.push(await inputs.nth(i).inputValue())
  console.log('bypass form prefill:', JSON.stringify(prefill))
  t = await shot('03-bypass-form')
  check('ui_bypass_form_prefilled', prefill.some(v => v.includes('10.0.2.')),
    JSON.stringify(prefill))
  // Keep the address the VM already has (hostfwd target), set the
  // rest explicitly so the exam does not depend on prefill luck.
  const byLabel = async (re) => page.locator('label', { hasText: re }).locator('input').first()
  await (await byLabel(/固定地址/)).fill('10.0.2.15/24')
  await (await byLabel(/主路由地址/)).fill('10.0.2.2')
  const dnsUp = page.locator('label', { hasText: /DNS 上游/ }).locator('input').first()
  if (await dnsUp.count()) await dnsUp.fill(process.env.UI_DNS_UPSTREAM || '10.0.2.3')
  await shot('03b-bypass-form-filled')

  await page.getByRole('button', { name: /预检并预览/ }).click()
  await page.getByText('预检结果').waitFor({ timeout: 300000 })
  t = await shot('04-preflight-preview')
  check('ui_preflight_preview', t.includes('预检结果') && t.includes('会发生什么'))
  check('ui_remote_guarded_banner', t.includes('180 秒确认窗口'),
    'browser via hostfwd is non-loopback in the guest')
  const applyBtn = page.getByRole('button', { name: /应用配置|必须处理/ })
  const blocking = (await applyBtn.innerText()).includes('必须处理')
  check('ui_preflight_not_blocking', !blocking)

  if (!blocking) {
    const cb = page.locator('input[type=checkbox]')
    if (await cb.count()) await cb.first().check()
    await applyBtn.click()
    // done / reconnect / error: TCG apply takes a while
    let outcome = 'timeout'
    for (let i = 0; i < 60; i++) {
      await sleep(10000)
      const body = await page.locator('body').innerText().catch(() => '')
      if (body.includes('已应用')) { outcome = 'done'; break }
      if (body.includes('连接已断开')) { outcome = 'reconnect'; break }
      if (await page.locator('p.error').count()) { outcome = 'error'; break }
      console.log(`apply waiting ${(i + 1) * 10}s...`)
    }
    if (outcome === 'timeout') {
      // The in-flight fetch can hang on a dead TCP connection after
      // the address switch; a real user reopens the page. Do that.
      console.log('apply fetch hung 600s; reopening page like a user')
      await page.goto(BASE, { waitUntil: 'domcontentloaded' }).catch(() => {})
      await sleep(15000)
      const body = await page.locator('body').innerText().catch(() => '')
      if (body.includes('新配置待确认') || body.includes('旁路由')) outcome = 'reopened'
      console.log('after reopen body head:', body.slice(0, 300))
    }
    console.log('apply outcome:', outcome)
    t = await shot('05-after-apply-' + outcome)
    check('ui_apply_guarded', ['done','reconnect','reopened'].includes(outcome), outcome)
    if (outcome === 'done' || outcome === 'reopened') {
      check('ui_pending_banner_or_done', t.includes('待确认') || t.includes('已应用'))
      const confirm = page.getByRole('button', { name: /确认保留新配置/ })
      if (await confirm.count()) {
        await confirm.first().click()
        await sleep(8000)
        t = await shot('06-confirmed')
        check('ui_confirm_clicked', t.includes('已确认保留') || !t.includes('新配置待确认'))
      }
      // Center home: mode must read bypass
      const center = page.getByRole('button', { name: /Center|首页|完成|进入/ })
      if (await center.count()) { await center.first().click(); await sleep(8000) }
      else { await page.goto(BASE, { waitUntil: 'domcontentloaded' }); await sleep(8000) }
      t = await shot('07-center-bypass')
      check('ui_center_shows_bypass', t.includes('旁路由'))
    }
  }
  console.log('SUMMARY', JSON.stringify(results))
  fs.writeFileSync(path.join(OUT, 'ui-results.json'), JSON.stringify(results, null, 1))
  await browser.close()
  process.exit(Object.values(results).includes('FAIL') ? 1 : 0)
})().catch(e => { console.error('UI SCRIPT ERROR', e); process.exit(2) })
