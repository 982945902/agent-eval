import assert from 'node:assert/strict'
import test from 'node:test'
import { abandoned, check, nativeJoin } from './omp-watchdog.mjs'

test('offline assignment waits ten minutes from the more recent update', () => {
  assert(!abandoned({offline_since: null, updated_at: 1}, 700000))
  assert(!abandoned({offline_since: 1, updated_at: 100001}, 700000))
  assert(!abandoned({offline_since: 100001, updated_at: 1}, 700000))
  assert(abandoned({offline_since: 100000, updated_at: 1}, 700000))
})

const row = { pid: 42, start: 'A', quiet: 150000, working: false, progress: 0, offline: 1000 }
const unexpected = () => assert.fail('unexpected stack sample')
const first = check(row, null, 150000, unexpected)

test('requires repeated observations of the same process without intervening progress', () => {
  const hit = check(row, first, 270000, () => true)
  assert.equal(hit.state, 'native_join')
  assert.equal(check(row, {...hit,reported:true}, 390000, unexpected).reported, true)
  for (const patch of [{ start: 'B' }, { pid: 41 }, { offline: null }, { quiet: 50 }, { progress: 260000 }]) {
    assert.notEqual(check({...row,...patch}, first, 270000, unexpected).state,'native_join')
  }
  assert.notEqual(check(row,first,800000,unexpected).state,'native_join')
})

test('an idle disconnected pane or online long tool does not imply failure', () => {
  for (const patch of [{}, {working:true,offline:null}]) {
    let state
    for (let t=150000;t<1200000;t+=120000) state=check({...row,...patch,quiet:t},state,t,()=>false)
    assert.ok(['disconnected','waiting'].includes(state.state))
  }
})

test('join must be on the sampled main thread', () => {
  const main='Analysis of sampling omp (pid 42) every 10 milliseconds\n  90 Thread_1 com.apple.main-thread\n'
  const join='  + pi_natives.darwin-arm64.node\n + _pthread_join\n + __ulock_wait\n'
  assert(nativeJoin(main+join,42))
  assert(!nativeJoin(main+join,43))
  assert(!nativeJoin(main+'    90 Thread_2: worker\n'+join,42))
})
