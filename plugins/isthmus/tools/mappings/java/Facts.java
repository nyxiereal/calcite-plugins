import com.google.gson.Gson;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.TreeMap;
import net.minecraft.SharedConstants;
import net.minecraft.commands.arguments.blocks.BlockStateParser;
import net.minecraft.core.BlockPos;
import net.minecraft.core.Registry;
import net.minecraft.core.component.DataComponents;
import net.minecraft.core.registries.BuiltInRegistries;
import net.minecraft.resources.RegistryDataLoader;
import net.minecraft.server.Bootstrap;
import net.minecraft.server.RegistryLayer;
import net.minecraft.server.WorldLoader;
import net.minecraft.server.packs.repository.ServerPacksSource;
import net.minecraft.tags.TagLoader;
import net.minecraft.world.item.component.Tool;
import net.minecraft.world.level.EmptyBlockGetter;
import net.minecraft.world.level.WorldDataConfiguration;
import net.minecraft.world.level.block.Block;
import net.minecraft.world.phys.shapes.VoxelShape;

// Query the loaded vanilla registries so tool tags include nested tag references.
public class Facts {
    static List<double[]> boxes(VoxelShape shape) {
        return shape.toAabbs().stream().map(b -> new double[]{
            b.minX, b.minY, b.minZ, b.maxX, b.maxY, b.maxZ
        }).toList();
    }

    record FactsRow(String state, String actor, String push, float hardness, boolean requires,
                    String sounds, List<double[]> boxes, List<double[]> outline,
                    double horizontal, double vertical, List<Float> tools) {}

    public static void main(String[] args) throws Exception {
        SharedConstants.tryDetectVersion();
        Bootstrap.bootStrap();
        var config = new WorldLoader.PackConfig(ServerPacksSource.createVanillaTrustedRepository(),
                WorldDataConfiguration.DEFAULT, false, true);
        try (var resources = config.createResourceManager().getSecond()) {
            var layers = RegistryLayer.createRegistryAccess();
            var tags = TagLoader.loadTagsForExistingRegistries(resources, layers.getLayer(RegistryLayer.STATIC));
            var context = TagLoader.buildUpdatedLookups(layers.getAccessForLoading(RegistryLayer.WORLD), tags);
            var world = RegistryDataLoader.load(resources, context, RegistryDataLoader.WORLD_REGISTRIES, Runnable::run).join();
            tags.forEach(Registry.PendingTags::apply);
            var access = layers.replaceFrom(RegistryLayer.WORLD, world).compositeAccess();
            BuiltInRegistries.DATA_COMPONENT_INITIALIZERS.build(access).forEach(p -> p.apply());
        }
        var tools = new TreeMap<String, Tool>();
        for (var item : BuiltInRegistries.ITEM) {
            var tool = item.components().get(DataComponents.TOOL);
            if (tool != null) tools.put(BuiltInRegistries.ITEM.getKey(item).toString(), tool);
        }
        var gson = new Gson();
        try (var out = Files.newBufferedWriter(Path.of("facts.jsonl"))) {
            out.write(gson.toJson(tools.keySet()));
            out.newLine();
            var level = EmptyBlockGetter.INSTANCE;
            var pos = BlockPos.ZERO;
            for (var state : Block.BLOCK_STATE_REGISTRY) {
                String actor = "";
                if (state.hasBlockEntity()) {
                    for (var type : BuiltInRegistries.BLOCK_ENTITY_TYPE) {
                        if (type.isValid(state)) {
                            actor = BuiltInRegistries.BLOCK_ENTITY_TYPE.getKey(type).getPath();
                            break;
                        }
                    }
                    if (actor.isEmpty()) throw new IllegalStateException(state.toString());
                }
                var speeds = new ArrayList<Float>();
                for (var tool : tools.values()) {
                    float speed = tool.getMiningSpeed(state);
                    speeds.add(tool.isCorrectForDrops(state) ? speed : -speed);
                }
                out.write(gson.toJson(new FactsRow(BlockStateParser.serialize(state), actor, state.getPistonPushReaction().name(),
                        state.getDestroySpeed(level, pos), state.requiresCorrectToolForDrops(),
                        state.getSounds().map(k -> k.identifier().getPath()).orElse(""),
                        boxes(state.getCollisionShape(level, pos)), boxes(state.getShape(level, pos)),
                        -state.getOffset(pos).x, -state.getOffset(pos).y, speeds)));
                out.newLine();
            }
        }
    }
}
