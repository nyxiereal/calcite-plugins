import java.io.PrintWriter;
import java.lang.reflect.*;
import java.util.*;
import net.minecraft.SharedConstants;
import net.minecraft.server.Bootstrap;
import net.minecraft.network.syncher.*;
import net.minecraft.world.entity.*;

// Extract wire facts only. Run against the libraries unpacked by the reports generator.
class Facts {
    public static void main(String[] args) throws Exception {
        SharedConstants.tryDetectVersion();
        Bootstrap.bootStrap();
        try (var out = new PrintWriter("facts.txt")) {
            for (var field : EntityDataSerializers.class.getFields()) {
                var serializer = (EntityDataSerializer<?>)field.get(null);
                out.println("serializer " + EntityDataSerializers.getSerializedId(serializer) + " " + field.getName());
            }
            for (var field : EntityTypes.class.getFields()) {
                if (field.getType() != EntityType.class) continue;
                var type = (EntityType<?>)field.get(null);
                var shape = type.getDimensions();
                var fields = new TreeMap<Integer, String>();
                Class<?> cls = (Class<?>)((ParameterizedType)field.getGenericType()).getActualTypeArguments()[0];
                for (; cls != null; cls = cls.getSuperclass()) {
                    for (var f : cls.getDeclaredFields()) {
                        if (f.getType() != EntityDataAccessor.class || !Modifier.isStatic(f.getModifiers())) continue;
                        f.setAccessible(true);
                        var key = (EntityDataAccessor<?>)f.get(null);
                        if (fields.put(key.id(), f.getName() + ":" + EntityDataSerializers.getSerializedId(key.serializer())) != null)
                            throw new AssertionError(f);
                    }
                }
                if (fields.lastKey() != fields.size()-1) throw new AssertionError(field);
                out.println(EntityType.getKey(type).getPath() + " " + shape.width() + " " + shape.height() + " " + shape.eyeHeight() + " " + String.join(" ", fields.values()));
            }
        }
    }
}
