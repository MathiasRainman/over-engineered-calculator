//! Builds the .wasm the game service embeds and calls it through a wasm
//! interpreter, the way the Go host does through wazero: no imports, scalars
//! in, results read from the module's memory.
//!
//! Needs the `wasm32-unknown-unknown` target:
//! `rustup target add wasm32-unknown-unknown`.

use std::path::PathBuf;
use std::process::Command;

use wasmi::{Engine, Instance, Linker, Memory, Module, Store};

const OK: i32 = 0;
const E_RANGE: i32 = 2;
const E_BUFFER: i32 = 4;

/// Builds the module with the `wasm` profile into its own target directory,
/// so the outer `cargo test` keeps its lock on the main one.
fn build_wasm() -> Vec<u8> {
    let manifest_dir = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    let workspace = manifest_dir.join("../..");
    let target_dir = workspace.join("target/wasm-test");
    let cargo = std::env::var("CARGO").unwrap_or_else(|_| "cargo".into());
    let status = Command::new(cargo)
        .current_dir(&workspace)
        .args([
            "build",
            "--quiet",
            "--profile",
            "wasm",
            "--target",
            "wasm32-unknown-unknown",
            "-p",
            "magnitude-wasm",
            "--target-dir",
        ])
        .arg(&target_dir)
        .status()
        .expect("run cargo");
    assert!(
        status.success(),
        "building the .wasm failed; is the wasm32-unknown-unknown target installed?"
    );
    let path = target_dir.join("wasm32-unknown-unknown/wasm/magnitude_wasm.wasm");
    std::fs::read(&path).unwrap_or_else(|e| panic!("read {}: {e}", path.display()))
}

struct Guest {
    store: Store<()>,
    instance: Instance,
    memory: Memory,
}

impl Guest {
    fn new() -> Self {
        let engine = Engine::default();
        let module = Module::new(&engine, build_wasm()).expect("valid module");
        assert_eq!(
            module.imports().count(),
            0,
            "the module must need nothing from the host"
        );
        let mut store = Store::new(&engine, ());
        let instance = Linker::<()>::new(&engine)
            .instantiate_and_start(&mut store, &module)
            .expect("instantiate");
        let memory = instance.get_memory(&store, "memory").expect("memory");
        Self {
            store,
            instance,
            memory,
        }
    }

    fn func<P: wasmi::WasmParams, R: wasmi::WasmResults>(
        &self,
        name: &str,
    ) -> wasmi::TypedFunc<P, R> {
        self.instance
            .get_typed_func::<P, R>(&self.store, name)
            .unwrap_or_else(|e| panic!("{name}: {e}"))
    }

    fn read(&self, ptr: i32, len: usize) -> Vec<u8> {
        let mut buf = vec![0; len];
        self.memory
            .read(&self.store, ptr as usize, &mut buf)
            .expect("in bounds");
        buf
    }

    fn read_value(&self, ptr: i32) -> (f64, i32) {
        let bytes = self.read(ptr, 16);
        (
            f64::from_le_bytes(bytes[0..8].try_into().unwrap()),
            i32::from_le_bytes(bytes[8..12].try_into().unwrap()),
        )
    }
}

#[test]
fn the_built_module_runs() {
    let mut g = Guest::new();

    let version = g.func::<(), i32>("mag_abi_version");
    assert_eq!(version.call(&mut g.store, ()).unwrap(), 1);

    let alloc = g.func::<i32, i32>("mag_alloc");
    let free = g.func::<(i32, i32), ()>("mag_free");
    let out = alloc.call(&mut g.store, 16).unwrap();
    assert_ne!(out, 0);
    assert_eq!(out % 8, 0);

    type Bin = (f64, i32, f64, i32, i32);
    let add = g.func::<Bin, i32>("mag_add");
    let sub = g.func::<Bin, i32>("mag_sub");
    let mul = g.func::<Bin, i32>("mag_mul");
    let mul_f64 = g.func::<(f64, i32, f64, i32), i32>("mag_mul_f64");
    let normalize = g.func::<(f64, i32, i32), i32>("mag_normalize");
    let cmp = g.func::<(f64, i32, f64, i32), i32>("mag_cmp");

    assert_eq!(normalize.call(&mut g.store, (1500.0, 0, out)).unwrap(), OK);
    assert_eq!(g.read_value(out), (1.5, 3));

    assert_eq!(add.call(&mut g.store, (1.5, 3, 2.5, 2, out)).unwrap(), OK);
    assert_eq!(g.read_value(out), (1.75, 3));

    assert_eq!(sub.call(&mut g.store, (1.5, 3, 2.5, 2, out)).unwrap(), OK);
    assert_eq!(g.read_value(out), (1.25, 3));

    assert_eq!(mul.call(&mut g.store, (2.0, 3, 3.0, 4, out)).unwrap(), OK);
    assert_eq!(g.read_value(out), (6.0, 7));

    assert_eq!(mul_f64.call(&mut g.store, (1.5, 3, 0.5, out)).unwrap(), OK);
    assert_eq!(g.read_value(out), (7.5, 2));

    let status = mul
        .call(&mut g.store, (1.0, i32::MAX, 1.0, 1, out))
        .unwrap();
    assert_eq!(status, E_RANGE);

    assert_eq!(cmp.call(&mut g.store, (1.5, 3, 2.5, 2)).unwrap(), 1);
    assert_eq!(cmp.call(&mut g.store, (2.5, 2, 1.5, 3)).unwrap(), -1);
    assert_eq!(cmp.call(&mut g.store, (1.5, 3, 1500.0, 0)).unwrap(), 0);
    assert_eq!(cmp.call(&mut g.store, (f64::NAN, 0, 1.0, 0)).unwrap(), 2);

    let format = g.func::<(f64, i32, i32, i32, i32, i32), i32>("mag_format");
    let buf = alloc.call(&mut g.store, 64).unwrap();
    let len_ptr = alloc.call(&mut g.store, 4).unwrap();
    let text = |g: &mut Guest, m: f64, e: i32, places: i32| -> String {
        let status = format
            .call(&mut g.store, (m, e, places, buf, 64, len_ptr))
            .unwrap();
        assert_eq!(status, OK);
        let len = u32::from_le_bytes(g.read(len_ptr, 4).try_into().unwrap());
        String::from_utf8(g.read(buf, len as usize)).unwrap()
    };
    assert_eq!(text(&mut g, 1.5, 3, 3), "1.500K");
    assert_eq!(text(&mut g, 1.2345, 7, 3), "12.345M");
    assert_eq!(text(&mut g, 3.2, 45, 2), "3.20e45");
    assert_eq!(text(&mut g, 0.0, 0, 3), "0");

    let status = format
        .call(&mut g.store, (1.5, 3, 3, buf, 2, len_ptr))
        .unwrap();
    assert_eq!(status, E_BUFFER);
    assert_eq!(
        u32::from_le_bytes(g.read(len_ptr, 4).try_into().unwrap()),
        6
    );

    free.call(&mut g.store, (buf, 64)).unwrap();
    free.call(&mut g.store, (len_ptr, 4)).unwrap();
    free.call(&mut g.store, (out, 16)).unwrap();
}
