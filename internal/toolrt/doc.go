// Package toolrt is the tool runtime contract over internal/llm: the only
// source of the tool shapes (Tool, Intent, Resumable), the per-call Scope and
// the execution and continuation functions (Exec, AwaitFunc). It is owned by
// the tools context; tools/app.Execute is the Exec and tools/app.AwaitCall the
// AwaitFunc. Other contexts register tools here downward.
//
// Guarantees of every Exec and AwaitFunc, enforced by toolrttest:
//
//   - Exec may be called concurrently. A call's result and progress belong
//     only to Scope.Exec; the caller commits results by Pos. Exec writes no
//     state of conversation, execution, inbox, run or work: progress goes
//     only through Scope.Emit, and a result too long for the model spills to
//     the World, or through files when there is none.
//   - Scope.Exec is only ever derived by kernel.DeriveExecID.
//   - Exec does not run anything on a ctx that is already done.
//   - An Intent tool has no side effects. ask_user_question is registered
//     only by inbox/tool and delegate only by run/delegatetool.
//   - After a Resumable call goes to the background its process is bound
//     only to the background Exec; the attempt's ctx no longer ends it.
//     YieldAfter <= 0 with a nil YieldNow never goes to the background.
//   - Exec never retries internally; whether a call may be dispatched again
//     is Traits.Idempotent.
//   - An AwaitFunc works from the Deferred's Handle alone, in any process.
//     One handle yields one result: awaiting it again gives the same Outcome.
//     A Deferred that is not background returns ErrNotAwaitable.
//
// Obligations of every tool:
//
//   - A plain InvokableTool gets its Scope only through WithScope; when
//     ScopeOf reports false it returns an error result and does nothing.
//   - A tool that needs a World and gets a nil one returns an error result.
//   - A tool that writes state of its own calls Leases.Check(*Scope.Lease) in
//     the same Tx; a nil Lease returns an error result and writes nothing.
package toolrt
