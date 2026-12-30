//! A host for unit tests: files, records, a clock and HTTP that the test answers. The rest of its
//! calls are unsupported.

// The host's own functions have these many.
#![allow(clippy::too_many_arguments)]

use std::{cell::RefCell, collections::HashMap};

use calcite_nbt::Tag;

pub use crate::abi::unsupported::*;

const BAD_ARGUMENT: i32 = -1;
const NOT_FOUND: i32 = -9;
/// The most bytes the real host takes for a record.
const MAX_RECORD: usize = 1 << 20;

/// An HTTP request the plugin made and hasn't got an answer to.
#[derive(Clone, Debug)]
pub struct Sent {
    pub op: u64,
    pub method: String,
    pub url: String,
    pub body: serde_json::Value,
}

#[derive(Default)]
pub struct Host {
    pub now: i64,
    /// What `config_read` gives, which is the file as it was when the plugin was loaded.
    pub config: Option<String>,
    pub files: HashMap<String, String>,
    pub records: HashMap<String, Vec<u8>>,
    /// A record that the host refuses, by its name.
    pub refused_record: Option<String>,
    pub sent: Vec<Sent>,
    pub log: Vec<String>,
    results: HashMap<u64, Vec<u8>>,
    /// The result that didn't fit, for `take_result`.
    left: Vec<u8>,
    ops: u64,
}

thread_local! {
    static HOST: RefCell<Host> = RefCell::default();
}

pub fn host<T>(run: impl FnOnce(&mut Host) -> T) -> T {
    HOST.with_borrow_mut(run)
}

impl Host {
    /// Answers a request, for the bridge's `on_http`.
    pub fn answer(&mut self, op: u64, status: i32, body: &serde_json::Value) {
        self.sent.retain(|sent| sent.op != op);
        let result = Tag::map([("ok", Tag::Byte(1)), ("status", Tag::Int(status)), ("body", Tag::Bytes(body.to_string().into_bytes()))]);
        self.results.insert(op, result.encode());
    }

    unsafe fn give(&mut self, data: Option<Vec<u8>>, out: *mut u8, cap: usize) -> i32 {
        let Some(data) = data else { return NOT_FOUND };
        let len = data.len();
        if len <= cap {
            unsafe { out.copy_from_nonoverlapping(data.as_ptr(), len) };
        } else {
            self.left = data;
        }
        len as i32
    }
}

unsafe fn bytes(at: *const u8, len: usize) -> Vec<u8> {
    unsafe { std::slice::from_raw_parts(at, len) }.to_vec()
}

unsafe fn text(at: *const u8, len: usize) -> String {
    String::from_utf8(unsafe { bytes(at, len) }).unwrap()
}

pub unsafe fn log(_: u64, _: u32, at: *const u8, len: usize) -> i32 {
    host(|host| host.log.push(unsafe { text(at, len) }));
    0
}

pub unsafe fn last_error(_: u64, out: *mut u8, cap: usize) -> i32 {
    host(|host| unsafe { host.give(Some(b"refused by the test".to_vec()), out, cap) })
}

pub unsafe fn take_result(_: u64, out: *mut u8, cap: usize) -> i32 {
    host(|host| {
        let left = std::mem::take(&mut host.left);
        unsafe { host.give(Some(left), out, cap) }
    })
}

pub unsafe fn server_now_millis(_: u64, out: *mut i64) -> i32 {
    unsafe { *out = host(|host| host.now) };
    0
}

pub unsafe fn config_read(_: u64, out: *mut u8, cap: usize) -> i32 {
    host(|host| unsafe { host.give(host.config.clone().map(String::into_bytes), out, cap) })
}

pub unsafe fn data_folder_read(_: u64, path: *const u8, len: usize, out: *mut u8, cap: usize) -> i32 {
    host(|host| unsafe { host.give(host.files.get(&text(path, len)).map(|text| text.clone().into_bytes()), out, cap) })
}

pub unsafe fn data_read(_: u64, _: u32, _: u64, _: u32, name: *const u8, len: usize, out: *mut u8, cap: usize) -> i32 {
    host(|host| unsafe { host.give(host.records.get(&text(name, len)).cloned(), out, cap) })
}

pub unsafe fn data_write(_: u64, _: u32, _: u64, _: u32, name: *const u8, len: usize, data: *const u8, data_len: usize) -> i32 {
    host(|host| {
        let name = unsafe { text(name, len) };
        if data_len > MAX_RECORD || host.refused_record.as_ref() == Some(&name) {
            return BAD_ARGUMENT;
        }
        host.records.insert(name, unsafe { bytes(data, data_len) });
        0
    })
}

pub unsafe fn data_remove(_: u64, _: u32, _: u64, _: u32, name: *const u8, len: usize) -> i32 {
    host(|host| host.records.remove(&unsafe { text(name, len) }).map_or(NOT_FOUND, |_| 0))
}

pub unsafe fn async_http(_: u64, request: *const u8, len: usize, _: u32, out: *mut u64) -> i32 {
    let request = Tag::decode(&unsafe { bytes(request, len) }).unwrap();
    let body = match request.get("body") {
        Some(Tag::Bytes(body)) => serde_json::from_slice(body).unwrap(),
        _ => serde_json::Value::Null,
    };
    host(|host| {
        host.ops += 1;
        unsafe { *out = host.ops };
        host.sent.push(Sent { op: host.ops, method: request.text("method").unwrap().into(), url: request.text("url").unwrap().into(), body });
    });
    0
}

pub unsafe fn async_result(_: u64, op: u64, out: *mut u8, cap: usize) -> i32 {
    host(|host| {
        let result = host.results.remove(&op);
        unsafe { host.give(result, out, cap) }
    })
}

pub unsafe fn async_cancel(_: u64, op: u64) -> i32 {
    host(|host| host.sent.retain(|sent| sent.op != op));
    0
}
