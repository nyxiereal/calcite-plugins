//! Measures how much voice one server carries: `load <players> <speakers> [<seconds>]`.
//!
//! Every player stands where all others hear them. Speakers send a packet of 80 bytes, as the
//! mod's codec makes on average, each 20 ms. It has the voice thread and the hub as they are in
//! the server, on this machine's own network.

use std::{
    net::{SocketAddr, UdpSocket},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering::Relaxed},
    },
    time::{Duration, Instant},
};

use voicechat::{
    config::Config,
    hub::{Hub, Place},
    voice::{Voice, lock},
    wire::{self, Cipher, MAX_DATAGRAM, Reader},
};

const FRAME: Duration = Duration::from_millis(20);

struct Client {
    socket: UdpSocket,
    session: u128,
    cipher: Cipher,
}

impl Client {
    fn say(&self, text: &[u8]) {
        let datagram = self.cipher.datagram(text);
        let out = [&[0xFF], &self.session.to_be_bytes()[..], &datagram[1..]].concat();
        self.socket.send(&out).unwrap();
    }

    fn hear(&self) -> Option<Vec<u8>> {
        let mut buffer = [0; MAX_DATAGRAM];
        let len = self.socket.recv(&mut buffer).ok()?;
        self.cipher.open(Reader(&buffer[1..len]).bytes(MAX_DATAGRAM)?)
    }
}

/// The processor time this process's voice thread has used.
fn thread_time() -> Duration {
    let ticks = std::fs::read_dir("/proc/self/task").into_iter().flatten().flatten().find_map(|task| {
        let stat = std::fs::read_to_string(task.path().join("stat")).ok()?;
        let fields: Vec<&str> = stat.rsplit_once(')')?.1.split_whitespace().collect();
        stat.contains("(voicechat)").then(|| fields[11].parse::<u64>().unwrap() + fields[12].parse::<u64>().unwrap())
    });
    Duration::from_millis(ticks.unwrap_or(0) * 10)
}

fn main() {
    let mut args = std::env::args().skip(1).map(|arg| arg.parse::<usize>().expect("a number"));
    let (players, speakers) = (args.next().expect("how many players"), args.next().expect("how many speakers"));
    let seconds = args.next().unwrap_or(5);
    let port = UdpSocket::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    let server = SocketAddr::from(([127, 0, 0, 1], port));
    let hub = Arc::new(Mutex::new(Hub::new(Config::read(&format!("port = {port}\nbind_address = \"127.0.0.1\"")).unwrap())));
    let voice = Voice::start(hub.clone()).unwrap();
    std::thread::sleep(Duration::from_millis(100));

    let mut clients = Vec::new();
    for handle in 0..players as u64 {
        let id = u128::from(handle) + 1;
        let secret = {
            let mut hub = lock(&hub);
            hub.join(id, handle, format!("P{handle}"), Instant::now());
            hub.place(handle, Place { world: 1, at: [0.0; 3], spectator: false });
            hub.greet(handle, 20);
            hub.payloads().into_iter().rfind(|payload| payload.channel == "voicechat:secret").unwrap()
        };
        let socket = UdpSocket::bind("127.0.0.1:0").unwrap();
        socket.connect(server).unwrap();
        socket.set_read_timeout(Some(Duration::from_millis(200))).unwrap();
        let client = Client { socket, session: id, cipher: Cipher::new(secret.data[..16].try_into().unwrap()) };
        for (say, answer) in [(5, 6), (9, 10)] {
            client.say(&[say]);
            while client.hear().expect("an answer")[0] != answer {}
        }
        clients.push(client);
    }
    lock(&hub).payloads();

    let (stop, start) = (AtomicBool::new(false), Instant::now());
    let before = thread_time();
    let mut delays: Vec<u32> = std::thread::scope(|scope| {
        let listeners: Vec<_> = clients
            .iter()
            .map(|client| {
                let stop = &stop;
                scope.spawn(move || {
                    let mut delays = Vec::new();
                    while !stop.load(Relaxed) {
                        match client.hear() {
                            Some(text) if text[0] == wire::KEEP_ALIVE[0] => client.say(&text),
                            Some(text) => {
                                // The audio starts with the time it was sent at, after two IDs and its length.
                                let sent = u64::from_be_bytes(text[34..42].try_into().unwrap());
                                delays.push((start.elapsed().as_micros() as u64 - sent) as u32);
                            }
                            None => {}
                        }
                    }
                    delays
                })
            })
            .collect();
        for number in 0..(seconds * 50) as i64 {
            for (at, client) in clients[..speakers].iter().enumerate() {
                // Spread over the frame, as clients aren't in step.
                let due = FRAME * number as u32 + FRAME * at as u32 / speakers as u32;
                std::thread::sleep(due.saturating_sub(start.elapsed()));
                let mut audio = [7; 80];
                audio[..8].copy_from_slice(&(start.elapsed().as_micros() as u64).to_be_bytes());
                let mut text = vec![1];
                wire::put_bytes(&mut text, &audio);
                text.extend(number.to_be_bytes());
                text.push(0);
                client.say(&text);
            }
        }
        std::thread::sleep(Duration::from_millis(300));
        stop.store(true, Relaxed);
        listeners.into_iter().flat_map(|listener| listener.join().unwrap()).collect()
    });
    let used = thread_time() - before;
    drop(voice);

    delays.sort_unstable();
    let expected = seconds * 50 * speakers * (players - 1);
    let at = |share: f64| f64::from(delays[((delays.len() - 1) as f64 * share) as usize]) / 1000.0;
    println!(
        "{players} players, {speakers} speaking: {:.2}% of {} packets a second arrived, after {:.2} ms, 99% within {:.2} ms; the voice thread was busy {:.0}% of the time",
        delays.len() as f64 / expected as f64 * 100.0,
        expected / seconds,
        at(0.5),
        at(0.99),
        used.as_secs_f64() / seconds as f64 * 100.0
    );
}
