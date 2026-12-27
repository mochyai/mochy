# Kotlinx Serialization (annotation-driven so R8 shrinks unused types safely)
-keepattributes *Annotation*, InnerClasses, Signature, EnclosingMethod, RuntimeVisibleAnnotations, AnnotationDefault
-dontnote kotlinx.serialization.**

-keepclassmembers class kotlinx.serialization.json.** {
    *** Companion;
}
-keepclasseswithmembers class kotlinx.serialization.json.** {
    kotlinx.serialization.KSerializer serializer(...);
}

# Keep Companion fields for @Serializable classes
-if @kotlinx.serialization.Serializable class **
-keepclassmembers class <1> {
    static <1>$Companion Companion;
}

# Keep serializer() on default and named companion objects of @Serializable classes
-if @kotlinx.serialization.Serializable class ** {
    static **$* *;
}
-keepclassmembers class <2>$<3> {
    kotlinx.serialization.KSerializer serializer(...);
}

# Keep INSTANCE.serializer() for @Serializable objects
-if @kotlinx.serialization.Serializable class ** {
    public static ** INSTANCE;
}
-keepclassmembers class <1> {
    public static <1> INSTANCE;
    kotlinx.serialization.KSerializer serializer(...);
}

# Keep generated $serializer classes and descriptor metadata
-keep,includedescriptorclasses class com.mochy.android.**$$serializer { *; }

# Keep @SerialName-annotated fields
-keepclasseswithmembers class ** {
    @kotlinx.serialization.SerialName <fields>;
}

# Keep enum values()/valueOf(String) for @Serializable enums
-if @kotlinx.serialization.Serializable enum **
-keepclassmembers enum <1> {
    public static **[] values();
    public static ** valueOf(java.lang.String);
}

# OkHttp & Okio
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn org.conscrypt.**
-dontwarn org.bouncycastle.**
-dontwarn org.openjsse.**
-dontwarn javax.annotation.**
-keepnames class okhttp3.internal.publicsuffix.PublicSuffixDatabase
-keepclassmembers class okhttp3.internal.publicsuffix.PublicSuffixDatabase {
    public static okhttp3.internal.publicsuffix.PublicSuffixDatabase get();
}
