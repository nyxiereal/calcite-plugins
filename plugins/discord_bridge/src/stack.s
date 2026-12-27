# Rust has no stable way to set the stack pointer. See `memory.rs`.
	.globaltype	__stack_pointer, i32
	.globl	reset_stack
	.type	reset_stack,@function
reset_stack:
	.functype	reset_stack () -> ()
	i32.const	__stack_high
	global.set	__stack_pointer
	end_function
