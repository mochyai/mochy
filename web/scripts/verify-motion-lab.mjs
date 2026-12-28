import assert from 'node:assert/strict'
import fs from 'node:fs'
const url = process.env.MOTION_LAB_URL || 'http://127.0.0.1:5411/chat-motion-lab.html'
const target = await (
  await fetch('http://127.0.0.1:9222/json/new?' + encodeURIComponent(url), { method: 'PUT' })
).json()
const socket = new WebSocket(target.webSocketDebuggerUrl)
await new Promise((r) => socket.addEventListener('open', r, { once: true }))
const pending = new Map()
let id = 0
const errors = []
const requests = []
socket.onmessage = (e) => {
  const v = JSON.parse(e.data)
  if (v.method === 'Runtime.exceptionThrown') errors.push(v.params.exceptionDetails)
  if (
    v.method === 'Network.requestWillBeSent' &&
    new URL(v.params.request.url).pathname.startsWith('/api/')
  )
    requests.push(v.params.request.url)
  if (v.id) {
    const p = pending.get(v.id)
    pending.delete(v.id)
    if (p) v.error ? p.reject(v.error) : p.resolve(v.result)
  }
}
const call = (method, params = {}) =>
  new Promise((resolve, reject) => {
    const command = ++id
    const timer = setTimeout(() => {
      pending.delete(command)
      reject(new Error('CDP command timed out: ' + method))
    }, 30000)
    pending.set(command, {
      resolve: (v) => {
        clearTimeout(timer)
        resolve(v)
      },
      reject: (e) => {
        clearTimeout(timer)
        reject(e)
      },
    })
    socket.send(JSON.stringify({ id: command, method, params }))
  })
const evaluate = async (expression) => {
  const r = await call('Runtime.evaluate', {
    expression,
    returnByValue: true,
    awaitPromise: true,
    replMode: true,
  })
  if (r.exceptionDetails) throw Error(JSON.stringify(r.exceptionDetails))
  return r.result.value
}
const wait = (ms) => new Promise((r) => setTimeout(r, ms))
const button = (text) =>
  evaluate(`[...document.querySelectorAll('button')].find(b=>b.textContent==='${text}')?.click()`)
try {
  await call('Runtime.enable')
  await call('Network.enable')
  await call('Page.enable')
  await call('Page.bringToFront')
  await call('Emulation.setFocusEmulationEnabled', { enabled: true })
  await call('Emulation.setDeviceMetricsOverride', {
    width: 1600,
    height: 1000,
    deviceScaleFactor: 1,
    mobile: false,
  })
  for (let i = 0; i < 120; i++) {
    if (await evaluate(`!!document.querySelector('#scenario')`)) break
    await wait(100)
  }
  const scenarios = await evaluate(
    `[...document.querySelector('#scenario').options].map(o=>o.value)`
  )
  assert.equal(scenarios.length, 26, 'all original Motion Lab scenarios are retained')
  const results = []
  for (let idx = 0; idx < scenarios.length; idx++) {
    const scenario = scenarios[idx]
    if (process.env.SCENARIO && scenario !== process.env.SCENARIO) continue
    await call('Page.bringToFront')
    await evaluate(`window.previousLabFrame=document.querySelector('iframe')`)
    await evaluate(
      `(()=>{const s=document.querySelector('#scenario');s.selectedIndex=${idx};s.dispatchEvent(new Event('change',{bubbles:true}))})()`
    )
    let ready = false
    for (let i = 0; i < 200; i++) {
      if (
        await evaluate(
          `document.querySelector('iframe')!==window.previousLabFrame && [...document.querySelectorAll('button')].some(b=>b.textContent==='播放'&&!b.disabled)`
        )
      ) {
        ready = true
        break
      }
      await wait(50)
    }
    assert(ready, 'iframe failed to initialize: ' + scenario)
    const failure = await evaluate(`document.querySelector('[role=alert]')?.textContent`)
    assert(!failure, scenario + ': ' + failure)
    await evaluate(
      `(()=>{const s=document.querySelector('[aria-label="播放速度"]');s.value='16';s.dispatchEvent(new Event('change',{bubbles:true}))})()`
    )
    await button('播放')
    const duration = await evaluate(`Number(document.querySelector('input[type=range]').max)`)
    let played = false
    for (let i = 0; i < 200; i++) {
      await wait(100)
      if (
        await evaluate(
          `Number(document.querySelector('output').textContent.split('/')[0])>=${duration / 1000}`
        )
      ) {
        played = true
        break
      }
    }
    assert(played, 'clock did not reach scenario end: ' + scenario)
    await button('暂停')
    const result = await evaluate(
      `({error:document.querySelector('[role=alert]')?.textContent||'',text:document.querySelector('iframe').contentDocument.body.innerText,bubbleText:[...document.querySelector('iframe').contentDocument.querySelectorAll('.chat-share-message-row')].map(e=>e.innerText).join('\\n'),task:document.querySelector('iframe').contentDocument.querySelector('[data-testid=background-tool]')?.innerText,ask:document.querySelector('iframe').contentDocument.querySelector('[data-testid=ask-user-status]')?.innerText,picked:document.querySelector('iframe').contentDocument.querySelectorAll('[data-testid=ask-user] .ask-user-option.is-selected').length,countdown:!!document.querySelector('iframe').contentDocument.querySelector('.ask-user-countdown'),bubbles:document.querySelector('iframe').contentDocument.querySelectorAll('.chat-share-message-row').length,position:document.querySelector('output').textContent})`
    )
    const gap = await evaluate(`document.querySelector('.lab-gap')?.textContent`)
    assert(!gap, scenario + ': ' + gap)
    assert(result.bubbles > 0, scenario + ' must render production message rows')
    assert(!result.text.includes('配置加载失败'), scenario + ' configuration failed')
    const taskStates = {
      background: /已完成/,
      automatic: /已完成/,
      failed: /失败/,
      cancelled: /已取消/,
      timed_out: /已超时/,
      interrupted: /已中断/,
    }
    if (taskStates[scenario])
      assert.match(result.task ?? '', taskStates[scenario], scenario + ' background terminal state')
    if (scenario === 'error') {
      assert.match(result.bubbleText, /请求失败，本轮已停止/)
      assert(
        result.bubbleText
          .replace(/\s+/g, ' ')
          .includes(
            'failed to create response: POST "https://api.example.com/v1/responses": 502 Bad Gateway ' +
              '{"error":{"message":"The upstream server closed the connection before sending a complete response.","type":"upstream_error","code":"upstream_connection_closed"},"request_id":"demo-request-001"}'
          ),
        'the complete upstream error must remain visible'
      )
    }
    if (scenario === 'queue')
      assert.match(result.bubbleText, /完成后给我一个总结/, 'delivered queue message persisted')
    if (scenario === 'branch')
      assert.match(result.bubbleText, /2\/2/, 'branch must load through production action and API')
    if (scenario.startsWith('ask_')) {
      assert.equal(result.countdown, false, scenario + ' countdown removed after settling')
      const expected = {
        ask_answer: ['已回答', 1],
        ask_timeout: ['无人作答，模型已自行判断继续', 0],
        ask_engaged: ['已回答', 2],
      }
      assert.deepEqual([result.ask, result.picked], expected[scenario], scenario + ' answer state')
    }
    results.push({ scenario, ...result })
    console.log(
      JSON.stringify({
        scenario,
        error: result.error,
        characters: result.text.length,
        position: result.position,
      })
    )
  }
  fs.writeFileSync(
    '/tmp/experience-lab-results.json',
    JSON.stringify({ results, errors, requests }, null, 2)
  )
  assert.equal(errors.length, 0, JSON.stringify(errors))
  assert.equal(requests.length, 0, 'real API escaped: ' + requests.join(','))
  assert(
    results.every((r) => !r.error),
    'scenario errors: ' + JSON.stringify(results.filter((r) => r.error))
  )
  if (!process.env.SCENARIO || process.env.SCENARIO === 'text')
    assert(
      results.find((r) => r.scenario === 'text').bubbleText.includes('这里是第二轮回复'),
      'real conversation did not render second round'
    )
  if (!process.env.SCENARIO || process.env.SCENARIO === 'history')
    assert(
      results.find((r) => r.scenario === 'history').bubbleText.includes('历史消息 6'),
      'history was not loaded through real API'
    )
  await call('Emulation.setDeviceMetricsOverride', {
    width: 390,
    height: 844,
    deviceScaleFactor: 1,
    mobile: true,
  })
  await evaluate(
    `(()=>{const s=document.querySelector('#scenario');s.value='markdown';s.dispatchEvent(new Event('change',{bubbles:true}))})()`
  )
  await wait(1000)
  await button('播放')
  await wait(2000)
  await button('暂停')
  const screenshot = await call('Page.captureScreenshot', { format: 'png' })
  fs.writeFileSync('/tmp/experience-lab-mobile.png', Buffer.from(screenshot.data, 'base64'))
  fs.writeFileSync(
    '/tmp/experience-lab-results.json',
    JSON.stringify({ results, errors, requests }, null, 2)
  )
  // Port the AskUserQuestion worktree's presence/countdown motion checks to
  // the shared production iframe. All time controls use the normal Lab protocol.
  await evaluate(`window.askLabState={};window.addEventListener('message',e=>{
    if(e.source!==document.querySelector('iframe')?.contentWindow)return;
    if(e.data.type==='motion-lab:stages')window.askLabState.stages=e.data.stages;
    if(e.data.type==='motion-lab:position')window.askLabState.elapsed=e.data.elapsed;
    if(e.data.type==='motion-lab:ready')window.askLabState.ready=true;
  })`)
  const selectAsk = async () => {
    await evaluate(
      `window.askLabState={};const s=document.querySelector('#scenario');s.value='ask_answer';s.dispatchEvent(new Event('change',{bubbles:true}))`
    )
    for (let i = 0; i < 200; i++) {
      if (await evaluate(`!!window.askLabState.ready && !!window.askLabState.stages`)) return
      await wait(50)
    }
    assert.fail('AskUserQuestion iframe did not initialize')
  }
  const advanceTo = async (at) => {
    await evaluate(
      `document.querySelector('iframe').contentWindow.postMessage({type:'motion-lab:control',seek:${at},paused:true},location.origin)`
    )
    for (let i = 0; i < 200; i++) {
      if (await evaluate(`window.askLabState.elapsed>=${at - 0.001}`)) return
      await wait(20)
    }
    assert.fail('AskUserQuestion clock did not reach ' + at)
  }
  const stageTo = async (label) => {
    const at = await evaluate(
      `window.askLabState.stages.find(s=>s.label.includes(${JSON.stringify(label)}))?.at`
    )
    assert.equal(typeof at, 'number', 'stage exists: ' + label)
    await advanceTo(at + 0.01)
  }
  const revealHeight = () =>
    evaluate(`(()=>{
    const row=document.querySelector('iframe').contentDocument.querySelector('.ask-user-countdown')?.closest('.ask-user-reveal');
    return row ? row.getBoundingClientRect().height : -1;
  })()`)
  const frames = async (count) => {
    const heights = []
    for (let i = 0; i < count; i++) {
      const at = await evaluate(`window.askLabState.elapsed`)
      await advanceTo(at + 16.67)
      heights.push(Math.round(await revealHeight()))
    }
    return heights
  }
  for (const width of [1600, 390]) {
    await call('Emulation.setDeviceMetricsOverride', {
      width,
      height: width === 390 ? 844 : 1000,
      deviceScaleFactor: 1,
      mobile: width === 390,
    })
    await selectAsk()
    await stageTo('强制展开')
    await frames(4)
    assert.equal(await revealHeight(), -1, 'watched question has no countdown')
    await stageTo('失焦')
    const growing = await frames(24)
    const full = Math.max(...growing)
    assert(full > 20, 'countdown appears on leaving: ' + growing)
    assert(
      growing.some((h) => h > 0 && h < full - 2),
      'countdown grows through intermediate frames: ' + growing
    )
    await stageTo('回到页面')
    const shrinking = await frames(24)
    assert.equal(shrinking.at(-1), -1, 'countdown removed on returning: ' + shrinking)
    assert(
      shrinking.some((h) => h > 0 && h < full - 2),
      'countdown shrinks through intermediate frames: ' + shrinking
    )
    assert(
      !shrinking.slice(shrinking.indexOf(-1)).some((h) => h > 0),
      'countdown never reappears after collapse'
    )
    await stageTo('结果到达')
    const answered = await evaluate(
      `(()=>{const d=document.querySelector('iframe').contentDocument;return [d.querySelector('[data-testid=ask-user-status]')?.innerText,d.querySelectorAll('[data-testid=ask-user] .ask-user-option.is-selected').length]})()`
    )
    assert.deepEqual(answered, ['已回答', 1], 'real single answer submission at ' + width + 'px')
    console.log('PASS AskUserQuestion presence, countdown motion and submission', {
      width,
      growing,
      shrinking,
    })
  }
  // Preserve the original Motion Lab's animation regression checks against
  // the shared production bubble, now inside the isolated iframe.
  await call('Emulation.setDeviceMetricsOverride', {
    width: 1600,
    height: 1000,
    deviceScaleFactor: 1,
    mobile: false,
  })
  await evaluate(
    `window.askLabState={};window.previousLabFrame=document.querySelector('iframe');const s=document.querySelector('#scenario');s.value='text';s.dispatchEvent(new Event('change',{bubbles:true}))`
  )
  for (let i = 0; i < 200; i++) {
    if (
      await evaluate(
        `document.querySelector('iframe')!==window.previousLabFrame && [...document.querySelectorAll('button')].some(b=>b.textContent==='播放'&&!b.disabled)`
      )
    )
      break
    await wait(50)
  }
  await evaluate(
    `const s=document.querySelector('[aria-label="播放速度"]');s.value='0.1';s.dispatchEvent(new Event('change',{bubbles:true}))`
  )
  await stageTo('用户发送')
  // Backwards-filled animations leave getAnimations() on completion.
  // Retain the original to check its finished state and detect a restart.
  const bubbleState = () =>
    evaluate(
      `(()=>{const w=document.querySelector('iframe').contentWindow;const e=w.document.querySelector('.message-surface-enter');if(!e)return null;const a=window.entrance ??= e.getAnimations()[0];return {active:e.getAnimations().length,opacity:Number(w.getComputedStyle(e).opacity),state:a?.playState,time:a?.currentTime}})()`
    )
  assert(await bubbleState(), 'production user bubble was not mounted')
  await button('播放')
  await wait(1400)
  const middle = await bubbleState()
  assert(
    middle.opacity > 0 && middle.opacity < 1,
    'slow playback must expose an intermediate entrance frame: ' + JSON.stringify(middle)
  )
  await evaluate('await window.entrance.finished.then(() => true)')
  const finished = await bubbleState()
  assert.equal(finished.opacity, 1, 'completed entrance remains visible')
  assert.equal(finished.state, 'finished', 'completed entrance stays finished')
  for (const rate of ['4', '0.25', '1']) {
    await evaluate(
      `const s=document.querySelector('[aria-label="播放速度"]');s.value=${JSON.stringify(rate)};s.dispatchEvent(new Event('change',{bubbles:true}))`
    )
    await wait(100)
    assert.deepEqual(await bubbleState(), finished, 'speed change rewound a completed entrance')
  }
  await button('暂停')
  await wait(200)
  const position = await evaluate(`document.querySelector('output').textContent`)
  await wait(300)
  assert.equal(
    await evaluate(`document.querySelector('output').textContent`),
    position,
    'paused logical clock advanced'
  )
  await button('逐帧')
  await wait(100)
  assert.deepEqual(await bubbleState(), finished, 'stepping rewound a completed entrance')
  // Imported recordings tolerate missing reads. Only a constructed scenario
  // treats an unrecorded write as a difference that stops playback.
  // Not in REPL mode: it does not await a top-level async IIFE's promise.
  const evaluatePromise = async (expression) => {
    const r = await call('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
    })
    if (r.exceptionDetails) throw Error(JSON.stringify(r.exceptionDetails))
    return r.result.value
  }
  const replayAsRecording = (scenario, drop) =>
    evaluatePromise(`(async()=>{
      const { buildScenario } = await import('/src/dev/motion-lab/scenarios.ts')
      const bundle = buildScenario(${JSON.stringify(scenario)}).bundle
      if (${JSON.stringify(drop)}) {
        const snapshot = bundle.events[0]
        snapshot.meta.api = snapshot.meta.api.filter((item) => item.key !== ${JSON.stringify(drop)})
      }
      const frame = document.createElement('iframe')
      frame.style.cssText = 'position:fixed;left:0;top:0;width:1200px;height:800px;opacity:0'
      frame.src = document.querySelector('iframe').src
      const state = { errors: [], unrecorded: [], elapsed: 0 }
      const end = bundle.events.at(-1).offset_ms
      window.addEventListener('message', (e) => {
        if (e.source !== frame.contentWindow) return
        if (e.data.type === 'motion-lab:loaded')
          frame.contentWindow.postMessage({ type: 'motion-lab:init', bundle }, location.origin)
        if (e.data.type === 'motion-lab:ready')
          frame.contentWindow.postMessage({ type: 'motion-lab:control', speed: 16, paused: false }, location.origin)
        if (e.data.type === 'motion-lab:unrecorded') state.unrecorded.push(e.data.key)
        // As the Lab does: an error pauses the controls.
        if (e.data.type === 'motion-lab:error') {
          state.errors.push(e.data.message)
          frame.contentWindow.postMessage({ type: 'motion-lab:control', paused: true }, location.origin)
        }
        if (e.data.type === 'motion-lab:position') state.elapsed = e.data.elapsed
      })
      document.body.append(frame)
      const started = Date.now()
      while (Date.now() - started < 20000 && state.elapsed < end && !state.errors.length)
        await new Promise((r) => setTimeout(r, 100))
      const text = frame.contentDocument.body.innerText
      frame.remove()
      return { ...state, end, text }
    })()`)
  const recorded = await replayAsRecording('text')
  assert.deepEqual(recorded.errors, [], 'scenario bundle replays as a client recording')
  assert(recorded.elapsed >= recorded.end, 'client recording reached its end')
  assert(recorded.text.includes('这里是第二轮回复'), 'client recording rendered the second round')
  const missingRead = await replayAsRecording('text', 'GET /api/models')
  assert(missingRead.unrecorded.includes('GET /api/models'), 'missing read was reported')
  assert.deepEqual(missingRead.errors, [])
  assert(missingRead.elapsed >= missingRead.end, 'missing read did not stop the recording')
  assert(
    missingRead.text.includes('这里是第二轮回复'),
    'missing read did not prevent the second round'
  )

  // The Lab's text scenario is paused midway. Send through that frame's own
  // transport, then try stepping past the difference on its logical clock.
  const missing = await evaluatePromise(`(async()=>{
    const frame = document.querySelector('iframe').contentWindow
    const { transportFetch } = await frame.eval("import('/src/shared/api/transport.ts')")
    const errors = []
    const position = () => new Promise(resolve => {
      function receive(e) {
        if (e.source !== frame || e.data.type !== 'motion-lab:position') return
        window.removeEventListener('message', receive)
        resolve(e.data.elapsed)
      }
      window.addEventListener('message', receive)
    })
    window.addEventListener('message', e => {
      if (e.source === frame && e.data.type === 'motion-lab:error') errors.push(e.data.message)
    })
    const before = await position()
    const rejected = await transportFetch('/api/not-recorded', {method: 'POST'}).then(() => false, () => true)
    frame.postMessage({ type: 'motion-lab:control', step: 1000 }, location.origin)
    await position()
    return { errors, rejected, before, after: await position(), end: Number(document.querySelector('input[type=range]').max) }
  })()`)
  assert(missing.rejected, 'unrecorded write rejected')
  assert.deepEqual(missing.errors, [
    '回放与录制不一致：POST /api/not-recorded（录制里没有这个请求）',
  ])
  assert(missing.before > 0 && missing.before < missing.end, 'difference occurred during playback')
  assert.equal(missing.after, missing.before, 'playback stays stopped at the difference')
  console.log('PASS scenario bundle as client recording; unrecorded request fails and stops')
  assert.equal(errors.length, 0, JSON.stringify(errors))
  assert.equal(requests.length, 0, 'real API escaped: ' + requests.join(','))
  console.log(
    'PASS all constructed scenarios, API isolation, mobile, slow intermediate frame and stable completed entrance'
  )
} finally {
  socket.close()
}
