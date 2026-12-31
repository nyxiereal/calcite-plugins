# Known issues

## Calcite loses the cursor stack after a forced crash

Reproduced on the local Calcite deploy17 build for Java 26.4.1. A direct Java protocol 779 client and a Bedrock client through Isthmus recovered the same inventory.

1. Start a disposable Calcite world with crash-guard and crash-keep-players enabled. Join in survival.
2. Put eight diamonds in the first hotbar slot. Right-click that slot to put four on the cursor.
3. Run `restart`, close the inventory and verify that the hotbar holds eight diamonds again.
4. Repeat the split. Leave the inventory open. Run `save-all flush` and wait for the save to finish.
5. Kill only the disposable world's game child with SIGKILL. Leave its supervisor running. After recovery, close the inventory.

The player should still have eight diamonds. Both clients recovered four in the hotbar and an empty cursor. Closing the inventory did not restore the other four. Isthmus shows the inventory Calcite sent.

In Calcite source revision `0f218620c8`, `src/server/network.calx` includes the carried stack in `menu_drops` at line 181411. Both `player_save_snap` at line 21846 and `player_saves` at line 21949 add only stacks that fail `can_drop` to pending returns. Ordinary diamonds pass that check. The inventory writer in `src/world/inventory.calx` at line 226 saves the inventory slots and equipment. The menu cursor lives outside those slots. SIGKILL skips normal menu cleanup.

Run the paired test with a local Calcite executable and free loopback ports 27700 through 27749.

```sh
CALCITE=/path/to/calcite go test -count=1 -v -run '^TestCursorRecovery$' ./tests/e2e_inventory
```
