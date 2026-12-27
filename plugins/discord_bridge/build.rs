//! Assembles `src/stack.s` into the plugin.

use std::{env, path::Path, process::Command};

fn main() {
    println!("cargo::rerun-if-changed=src/stack.s");
    println!("cargo::rerun-if-env-changed=CLANG");
    if env::var("CARGO_CFG_TARGET_ARCH").as_deref() != Ok("wasm32") {
        return;
    }
    let clang = env::var("CLANG").unwrap_or_else(|_| "clang".into());
    let object = Path::new(&env::var("OUT_DIR").unwrap()).join("stack.o");
    let status = Command::new(&clang).args(["--target=wasm32", "-c", "src/stack.s", "-o"]).arg(&object).status();
    assert!(status.as_ref().is_ok_and(|status| status.success()), "{clang} couldn't assemble src/stack.s: {status:?}");
    println!("cargo::rustc-link-arg-cdylib={}", object.display());
}
