use sha2::{Digest, Sha256};
use std::{
    fs::{self, DirBuilder, File, OpenOptions},
    io::{self, Read, Seek, SeekFrom, Write},
    os::{
        fd::AsRawFd,
        unix::{
            fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, PermissionsExt},
            process::CommandExt,
        },
    },
    path::Path,
    process::{Command, Stdio},
    thread,
};

#[cfg(not(test))]
const IMAGE: &[u8] = include_bytes!(env!("ISTHMUS_BRIDGE"));
#[cfg(test)]
const IMAGE: &[u8] = b"test executable";
pub const DIR: &str = ".isthmus";
pub const DATA: &str = "plugins/isthmus";
const LOG: &str = ".isthmus/bridge.log";
pub const SOCKET: &str = ".isthmus/control.sock";

pub fn directory(path: &Path) -> io::Result<File> {
    if let Err(e) = DirBuilder::new().mode(0o700).create(path)
        && e.kind() != io::ErrorKind::AlreadyExists
    {
        return Err(e);
    }
    let dir = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_DIRECTORY)
        .open(path)?;
    let m = dir.metadata()?;
    if m.uid() != unsafe { libc::geteuid() } {
        return Err(io::Error::other("unsafe bridge directory owner"));
    }
    if path == Path::new(DATA) {
        dir.set_permissions(fs::Permissions::from_mode(0o700))?;
    } else if m.mode() & 0o777 != 0o700 {
        return Err(io::Error::other("unsafe bridge directory"));
    }
    Ok(dir)
}

fn checked(path: &Path, hash: &[u8]) -> io::Result<File> {
    let mut f = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(path)?;
    let meta = f.metadata()?;
    if !meta.is_file()
        || meta.len() != IMAGE.len() as u64
        || meta.mode() & 0o7777 != 0o700
        || meta.uid() != unsafe { libc::geteuid() }
    {
        return Err(io::Error::other("unsafe executable"));
    }
    let mut sha = Sha256::new();
    io::copy(&mut Read::by_ref(&mut f).take(meta.len()), &mut sha)?;
    if &sha.finalize()[..] != hash {
        return Err(io::Error::other("bridge checksum failed"));
    }
    Ok(f)
}

pub fn install(dir: &File) -> io::Result<File> {
    // Pin the checked directory even if its name changes during extraction.
    let base = format!("/proc/self/fd/{}", dir.as_raw_fd());
    let path = Path::new(&base).join("bridge");
    // The caller holds the directory lock, so no other extraction is in progress.
    for entry in fs::read_dir(&base)? {
        let entry = entry?;
        if entry
            .file_name()
            .as_encoded_bytes()
            .starts_with(b"bridge.tmp.")
        {
            let _ = fs::remove_file(entry.path());
        }
    }
    let hash = Sha256::digest(IMAGE);
    if let Ok(f) = checked(&path, &hash) {
        return Ok(f);
    }
    let mut random = [0; 16];
    File::open("/dev/urandom")?.read_exact(&mut random)?;
    let temp = path.with_extension(format!("tmp.{:032x}", u128::from_ne_bytes(random)));
    let mut out = OpenOptions::new()
        .create_new(true)
        .write(true)
        .mode(0o700)
        .open(&temp)?;
    let result = (|| {
        out.write_all(IMAGE)?;
        out.sync_all()?;
        drop(out);
        let file = checked(&temp, &hash)?;
        fs::rename(&temp, &path)?;
        Ok(file)
    })();
    if result.is_err() {
        let _ = fs::remove_file(temp);
    }
    result
}

fn log_file() -> io::Result<File> {
    let f = OpenOptions::new()
        .create(true)
        .append(true)
        .read(true)
        .mode(0o600)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(LOG)?;
    let m = f.metadata()?;
    if !m.is_file() || m.nlink() != 1 || m.uid() != unsafe { libc::geteuid() } {
        return Err(io::Error::other("unsafe bridge log"));
    }
    f.set_permissions(fs::Permissions::from_mode(0o600))?;
    Ok(f)
}

pub fn log_tail() -> io::Result<String> {
    let mut f = log_file()?;
    let size = f.metadata()?.len();
    f.seek(SeekFrom::Start(size.saturating_sub(4096)))?;
    let mut data = Vec::new();
    f.take(4096).read_to_end(&mut data)?;
    Ok(String::from_utf8_lossy(&data).into_owned())
}

pub fn launch(image: &File) -> io::Result<()> {
    let log = log_file()?;
    if log.metadata()?.len() >= 1024 * 1024 {
        log.set_len(0)?;
    }
    let mut cmd = Command::new(format!("/proc/self/fd/{}", image.as_raw_fd()));
    cmd.arg0("isthmus")
        .env_clear()
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(log);
    // Keep Command eligible for posix_spawn. The bridge closes inherited fds.
    let mut child = cmd.spawn()?;
    // Reload leaves this library mapped. Reap until the supervisor adopts the child.
    thread::spawn(move || {
        let _ = child.wait();
    });
    Ok(())
}

pub fn running() -> io::Result<bool> {
    let path = Path::new(DIR).join("bridge.lock");
    let f = OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .mode(0o600)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(path)?;
    if !f.metadata()?.is_file() {
        return Err(io::Error::other("unsafe bridge lock"));
    }
    match f.try_lock() {
        Ok(()) => Ok(false),
        Err(fs::TryLockError::WouldBlock) => Ok(true),
        Err(fs::TryLockError::Error(e)) => Err(e),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::symlink;
    #[test]
    fn setgid_and_stale_temp_files() {
        use std::os::unix::fs::PermissionsExt;
        let path = std::env::temp_dir().join(format!("isthmus-sgid-{}", std::process::id()));
        fs::create_dir(&path).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o2700)).unwrap();
        let stale = path.join(format!("bridge.tmp.{}", std::process::id()));
        fs::write(&stale, b"partial").unwrap();
        let dir = directory(&path).unwrap();
        install(&dir).unwrap();
        assert!(!stale.exists());
        fs::remove_dir_all(path).unwrap();
    }
    #[test]
    fn extraction_replaces_corruption_without_following_links() {
        let path = std::env::temp_dir().join(format!("isthmus-{}", std::process::id()));
        let dir = directory(&path).unwrap();
        let image = path.join("bridge");
        let other = path.join("other");
        fs::write(&other, b"untouched").unwrap();
        symlink(&other, &image).unwrap();
        assert!(directory(&image).is_err());
        install(&dir).unwrap();
        assert_eq!(fs::read(&other).unwrap(), b"untouched");
        fs::write(&image, vec![0; IMAGE.len()]).unwrap();
        install(&dir).unwrap();
        assert_eq!(fs::read(image).unwrap(), IMAGE);
        fs::remove_dir_all(path).unwrap();
    }
}
